package plugin

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestStdioBotDriverVerifyListenDeliverEdit(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 required for bot-stdio-v1 mock test")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "bot.py")
	src := `#!/usr/bin/env python3
import json, sys

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    kind = msg.get("method")
    rid = msg.get("id", "")
    if kind == "verify":
        creds = msg.get("credentials") or {}
        if creds.get("token") != "ok-secret":
            print(json.dumps({"id": rid, "status": "failed", "error": "invalid token"}), flush=True)
        else:
            print(json.dumps({"id": rid, "status": "ok", "bot": {"id": "b1", "name": "MockBot", "username": "mock_bot"}}), flush=True)
    elif kind == "start":
        print(json.dumps({"event": "state", "state": "online", "bot": {"id": "b1", "name": "MockBot", "username": "mock_bot"}}), flush=True)
        print(json.dumps({"event": "message", "message": {"id": "m1", "chatId": "c1", "chatType": "dm", "userId": "u1", "userName": "Alice", "text": "hello"}}), flush=True)
    elif kind == "deliver":
        print(json.dumps({"id": rid, "status": "ok", "receipt": {"messageId": "rm-1", "threadId": "t-1"}}), flush=True)
    elif kind == "edit_message":
        print(json.dumps({"id": rid, "status": "ok"}), flush=True)
`
	if err := os.WriteFile(script, []byte(src), 0o755); err != nil {
		t.Fatal(err)
	}

	drv := StdioBotDriver{
		Directory: dir,
		Command:   "bot.py",
		DataDir:   t.TempDir(),
	}

	ident, err := drv.Verify(context.Background(), map[string]string{"token": "ok-secret"})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if ident.ID != "b1" || ident.Name != "MockBot" {
		t.Fatalf("unexpected identity: %+v", ident)
	}

	if _, err := drv.Verify(context.Background(), map[string]string{"token": "bad"}); err == nil {
		t.Fatal("expected Verify error for bad token")
	}

	inst, err := drv.NewInstance(map[string]string{"token": "ok-secret"})
	if err != nil {
		t.Fatalf("NewInstance: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gotMsg := make(chan BotInboundMessage, 1)
	done := make(chan error, 1)
	go func() {
		done <- inst.Listen(ctx, nil, func(_ context.Context, msg BotInboundMessage) error {
			gotMsg <- msg
			return nil
		})
	}()

	select {
	case msg := <-gotMsg:
		if msg.ID != "m1" || msg.UserID != "u1" || msg.Text != "hello" {
			t.Fatalf("unexpected inbound message: %+v", msg)
		}
	case err := <-done:
		t.Fatalf("Listen exited early: %v", err)
	case <-ctx.Done():
		t.Fatal("timed out waiting for inbound message")
	}

	rec, err := inst.Deliver(ctx, BotDeliverRequest{ChatID: "c1", Text: "hi"})
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if rec.MessageID != "rm-1" {
		t.Fatalf("unexpected receipt: %+v", rec)
	}
	if err := inst.(BotEditableInstance).EditMessage(ctx, "c1", "rm-1", "hi edited"); err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	cancel()
	<-done
}
