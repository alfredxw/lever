package httpapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/model"
	"lever/internal/store"
)

func (f *fixture) waitNative(sessionID string) model.Session {
	f.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		session, err := store.Get[model.Session](context.Background(), f.a.Store.DB, "SELECT data FROM sessions WHERE id=?", sessionID)
		if err != nil {
			f.t.Fatal(err)
		}
		if session.NativeID != "" {
			return session
		}
		time.Sleep(15 * time.Millisecond)
	}
	f.t.Fatal("runtime did not bind its native session")
	return model.Session{}
}

func TestNegotiatedSteer(t *testing.T) {
	for _, kind := range []string{"antigravity", "pi", "acp"} {
		t.Run(kind, func(t *testing.T) {
			f := openFixture(t, app.Open).withLocalProviders()
			var agent model.Agent
			switch kind {
			case "pi":
				agent = f.piAgent()
			case "antigravity":
				agent = f.acpAgent(model.Provider{ID: kind, Name: kind})
			case "acp":
				agent = f.acpAgent(f.acpProvider("with-extension", "--steering-extension"))
			}
			chat := f.chat(agent)
			for _, follow := range []string{"change direction", "[reject-steer]", "[disconnect-steer]"} {
				if kind == "antigravity" && follow == "[reject-steer]" || kind == "acp" && follow == "[disconnect-steer]" {
					continue
				}
				active := f.send(chat.ID, "topic", "", "[steer-open]")
				for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(15 * time.Millisecond) {
					f.request("GET", "/runs/"+active.ID, nil, 200, &active)
					if active.CanSteer {
						break
					}
					if time.Now().After(deadline) || !model.Active(active.Status) {
						t.Fatalf("did not become steerable: %s: %s", active.Status, active.Error)
					}
				}
				var steer model.Run
				f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "reply", SessionID: active.SessionID, Delivery: "queue", Text: follow}, 200, &steer)
				f.request("POST", "/runs/"+steer.ID+"/queue", map[string]string{"action": "send"}, 200, nil)
				if follow == "[disconnect-steer]" {
					f.wait(active.ID, "unknown")
					if got := f.wait(steer.ID, "steered"); got.Error == "" {
						t.Fatal("ambiguous steer was confirmed")
					}
					continue
				}
				completed := f.wait(active.ID, "completed")
				if completed.CanSteer || !hasPauseTestOutput(completed, "before steer") {
					t.Fatal(completed)
				}
				if follow == "[reject-steer]" {
					if got := f.wait(steer.ID, "completed"); got.SteerRunID != "" {
						t.Fatal(got)
					}
					continue
				}
				if got := f.wait(steer.ID, "steered"); got.SteerRunID != active.ID || got.Error != "" || !hasPauseTestOutput(completed, "after: "+follow) {
					t.Fatal(got, completed)
				}
			}
		})
	}
}

func TestDeferredSteerIsBoundToOneRun(t *testing.T) {
	for _, kind := range []string{"antigravity", "pi"} {
		t.Run(kind, func(t *testing.T) {
			f := openFixture(t, app.Open).withLocalProviders()
			var agent model.Agent
			if kind == "pi" {
				agent = f.piAgent()
			} else {
				agent = f.acpAgent(model.Provider{ID: kind, Name: kind})
			}
			chat := f.chat(agent)
			first := f.send(chat.ID, "main", "", "[defer-steer] [steer-open]")
			if !first.SteerPending || first.CanSteer {
				t.Fatal(first)
			}
			var queued, deferred model.Run
			input := model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Delivery: "queue", Text: "next turn only"}
			f.request("POST", "/messages", input, 200, &queued)
			input.CommandID, input.Text, input.Delivery, input.SteerRunID = app.ID(), "change direction", "steer", first.ID
			f.request("POST", "/messages", input, 200, &deferred)
			if deferred.Status != "queued" || deferred.SteerRunID != first.ID {
				t.Fatal(deferred)
			}
			var status string
			if err := f.a.Store.DB.QueryRow(`SELECT status FROM runs WHERE id=?`, deferred.ID).Scan(&status); err != nil || status != "queued" {
				t.Fatal("delivery before native readiness", status, err)
			}
			if err := os.WriteFile(filepath.Join(f.root, "allow-steer"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			completed := f.wait(first.ID, "completed")
			hasSteered := slices.ContainsFunc(completed.Items, func(item model.Item) bool {
				return strings.HasPrefix(item.Text, "after: ") && strings.Contains(item.Text, "change direction")
			})
			hasQueued := slices.ContainsFunc(completed.Items, func(item model.Item) bool {
				return strings.Contains(item.Text, "next turn only")
			})
			if completed.SteerPending || !hasSteered || hasQueued {
				t.Fatal(completed)
			}
			if got := f.wait(deferred.ID, "steered"); got.Error != "" {
				t.Fatal(got)
			}
			if got := f.wait(queued.ID, "completed"); got.SteerRunID != "" {
				t.Fatal(got)
			}
			input.CommandID = app.ID()
			f.request("POST", "/messages", input, 409, nil)
		})
	}
}

func TestClaudeSteerPreservesInFlightTool(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(f.agent("claude"))
	first := f.send(chat.ID, "main", "", "[steer-tool]")
	f.waitNative(first.SessionID)
	var follow model.Run
	f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "new instruction", Delivery: "steer", SteerRunID: first.ID}, 200, &follow)
	got := f.wait(first.ID, "completed")
	hasNewInstruction := slices.ContainsFunc(got.Items, func(item model.Item) bool {
		return strings.Contains(item.Text, "new instruction")
	})
	if !hasPauseTestOutput(got, "before steer") || !hasNewInstruction {
		t.Fatal(got)
	}
	if ack := f.wait(follow.ID, "steered"); ack.Error != "" {
		t.Fatal(ack)
	}
	for _, item := range got.Items {
		if item.Kind == "tool" && item.Status == "completed" && strings.Contains(item.Text, "original tool finished") {
			return
		}
	}
	t.Fatal("no successful receipt from the original tool", got.Items)
}

func TestDeferredSteerFallsBackAfterChangedHandshake(t *testing.T) {
	f := openFixture(t, app.Open).withLocalProviders()
	config := f.acpProvider("changed-handshake", "--hold-initialize")
	chat := f.chat(f.acpAgent(config))
	gate := filepath.Join(f.root, "allow-steer")
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	f.request("GET", "/providers/"+config.ID+"/models?cwd="+url.QueryEscape(f.root), nil, 200, nil)
	if _, err := f.a.Store.DB.Exec(`UPDATE provider_catalogs SET data=json_set(data,'$.capabilities.steering',json('true')) WHERE provider_id=?`, config.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	first := f.send(chat.ID, "main", "", "[steer-open]")
	var follow model.Run
	f.request("POST", "/messages", model.SendInput{ChatID: chat.ID, CommandID: app.ID(), Operation: "main", Text: "next turn if unsupported", Delivery: "steer", SteerRunID: first.ID}, 200, &follow)
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	f.waitNative(first.SessionID)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(15 * time.Millisecond) {
		var current model.Run
		f.request("GET", "/runs/"+follow.ID, nil, 200, &current)
		if current.Status == "queued" && current.Delivery == "queue" && current.SteerRunID == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(current)
		}
	}
	f.request("POST", "/runs/"+first.ID+"/stop", map[string]bool{}, 200, nil)
}

func TestSessionsExecuteAndQueueIndependently(t *testing.T) {
	for _, runtime := range []string{"codex", "claude"} {
		t.Run(runtime, func(t *testing.T) {
			f := newFixture(t)
			agent := f.agent(runtime)
			chat := f.chat(agent)
			roots := []model.Run{
				f.send(chat.ID, "main", "", "[hang] main"),
				f.send(chat.ID, "topic", "", "[hang] topic A"),
				f.send(chat.ID, "topic", "", "[hang] topic B"),
			}
			queued := make([]model.Run, len(roots))
			natives := map[string]bool{}
			for i, root := range roots {
				f.wait(root.ID, "running")
				// Wait for actual provider identity, not just the launch status.
				session := f.waitNative(root.SessionID)
				if session.NativeID == "" || natives[session.NativeID] {
					t.Fatal("parallel sessions must own distinct native identities", session)
				}
				natives[session.NativeID] = true
				op := "reply"
				if i == 0 {
					op = "main"
				}
				f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: chat.ID, SessionID: root.SessionID, Operation: op, Text: "finish this session's queue", Delivery: "queue"}, 200, &queued[i])
				f.wait(queued[i].ID, "queued")
			}
			f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "cannot start a second main run"}, 409, nil)
			// Agent and writable Scope are not execution locks either.
			otherChat := f.chat(agent)
			other := f.send(otherChat.ID, "main", "", "same Agent and directory")
			f.wait(other.ID, "completed")
			otherChat = f.chat(f.agent(runtime))
			other = f.send(otherChat.ID, "main", "", "another Agent sharing the directory")
			f.wait(other.ID, "completed")

			f.request("POST", "/runs/"+roots[1].ID+"/stop", map[string]bool{}, 200, nil)
			f.wait(roots[1].ID, "interrupted")
			f.wait(queued[1].ID, "queued")
			f.wait(roots[0].ID, "running")
			f.wait(roots[2].ID, "running")
			f.request("POST", "/sessions/"+roots[1].SessionID+"/queue/resume", map[string]bool{}, 200, nil)
			f.wait(queued[1].ID, "completed")
			f.wait(queued[0].ID, "queued")
			f.wait(queued[2].ID, "queued")
			f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "finish main", Delivery: "steer"}, 200, nil)
			f.wait(roots[0].ID, "completed")
			f.wait(queued[0].ID, "completed")
			f.wait(roots[2].ID, "running")
			f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: chat.ID, SessionID: roots[2].SessionID, Operation: "reply", Text: "finish topic B", Delivery: "steer"}, 200, nil)
			f.wait(roots[2].ID, "completed")
			f.wait(queued[2].ID, "completed")
		})
	}
}

func TestQueueSteerAndRuntimeSwitch(t *testing.T) {
	for _, runtime := range []string{"codex", "claude"} {
		t.Run(runtime, func(t *testing.T) {
			f := newFixture(t)
			chat := f.chat(f.agent(runtime))
			first := f.send(chat.ID, "main", "", "[hang]")
			f.wait(first.ID, "running")
			command := model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "queued one", Delivery: "queue"}
			var queued, retry model.Run
			f.request("POST", "/messages", command, 200, &queued)
			f.request("POST", "/messages", command, 200, &retry)
			if queued.ID != retry.ID || queued.Status != "queued" {
				t.Fatal("queue acceptance was duplicated", queued, retry)
			}
			other := "claude"
			if runtime == "claude" {
				other = "codex"
			}
			var switched model.Run
			f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "queued switch", Delivery: "queue", Selection: &model.Selection{Provider: other}}, 200, &switched)
			command.CommandID, command.Delivery, command.Text = app.ID(), "steer", "please finish now"
			var steer model.Run
			f.request("POST", "/messages", command, 200, &steer)
			f.request("POST", "/messages", command, 200, &retry)
			if steer.ID != retry.ID {
				t.Fatal("steer acceptance was duplicated")
			}
			completed := f.wait(first.ID, "completed")
			f.wait(queued.ID, "completed")
			last := f.wait(switched.ID, "completed")
			if !last.Handoff {
				t.Fatal("queued runtime switch did not carry history")
			}
			messages := 0
			for _, item := range completed.Items {
				if item.Kind == "user" && item.Message.ID == steer.ID {
					messages++
				}
			}
			if messages != 1 {
				t.Fatalf("steer appears %d times in current run", messages)
			}
			var view model.ChatView
			f.request("GET", "/chats/"+chat.ID, nil, 200, &view)
			if len(view.Runs) != 3 {
				t.Fatalf("steer became an extra turn: %+v", view.Runs)
			}
			if !strings.Contains(last.Items[len(last.Items)-1].Text, "please finish now") {
				t.Fatal("steering input missing from handoff history")
			}
		})
	}
}

func TestSteerUsesActiveModelAndSavesNextSelection(t *testing.T) {
	for _, runtime := range []string{"codex", "claude"} {
		t.Run(runtime, func(t *testing.T) {
			f := newFixture(t)
			chat := f.chat(f.agent(runtime))
			current := model.Selection{Provider: runtime, Model: "active-model", Permission: "ask", Effort: "low"}
			first := model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "[hang] keep the active turn", Selection: &current}
			var active model.Run
			f.request("POST", "/messages", first, 200, &active)
			f.wait(active.ID, "running")
			native := f.waitNative(active.SessionID).NativeID

			next := model.Selection{Provider: runtime, Model: "review-model", Permission: "ask", Effort: "high", Fast: true, Speed: model.SpeedFast}
			input := model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "[hang] steer directly with different settings", Delivery: "steer", Selection: &next}
			var direct model.Run
			f.request("POST", "/messages", input, 200, &direct)
			if delivered := f.wait(direct.ID, "steered"); delivered.SteerRunID != active.ID || delivered.Selection != current || delivered.Error != "" {
				t.Fatalf("steer changed or missed the live turn: %+v", delivered)
			}
			if session := f.waitNative(active.SessionID); session.Selection != next || session.NativeID != native {
				t.Fatalf("steer lost the next-turn settings or native identity: %+v", session)
			}

			queuedSelection := next
			queuedSelection.Model, queuedSelection.Effort = "queued-model", "medium"
			var queued model.Run
			f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "finish with a queued steer", Delivery: "queue", Selection: &queuedSelection}, 200, &queued)
			f.request("POST", "/runs/"+queued.ID+"/queue", map[string]string{"action": "send"}, 200, nil)
			if delivered := f.wait(queued.ID, "steered"); delivered.SteerRunID != active.ID || delivered.Selection != current || delivered.Error != "" {
				t.Fatalf("queued steer changed or missed the live turn: %+v", delivered)
			}
			if completed := f.wait(active.ID, "completed"); completed.Selection != current {
				t.Fatalf("completed turn lost its original selection: %+v", completed.Selection)
			}

			// Replaying the first steer must preserve the latest selection.
			f.request("POST", "/messages", input, 200, nil)
			var followUp model.Run
			f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "[wire] new turn using session defaults"}, 200, &followUp)
			followUp = f.wait(followUp.ID, "completed")
			if followUp.Selection != queuedSelection || followUp.Handoff {
				t.Fatalf("new turn did not inherit the queued steer's selection: %+v", followUp)
			}
			var receipt map[string]any
			if len(followUp.Items) != 1 || json.Unmarshal([]byte(strings.TrimPrefix(followUp.Items[0].Text, "wire:")), &receipt) != nil {
				t.Fatalf("new turn did not report native settings: %+v", followUp.Items)
			}
			if receipt["native"] != native || receipt["model"] != queuedSelection.Model || receipt["effort"] != queuedSelection.Effort ||
				(runtime == "codex" && receipt["tier"] != "priority") || (runtime == "claude" && receipt["fast"] != true) {
				t.Fatal("runtime did not receive next-turn settings", receipt)
			}
		})
	}
}

func TestQueueEditsStopAndRestart(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(f.agent("codex"))
	first := f.send(chat.ID, "main", "", "[hang]")
	f.wait(first.ID, "running")
	f.waitNative(first.SessionID)
	var queued, removed model.Run
	command := model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "before edit", Delivery: "queue"}
	f.request("POST", "/messages", command, 200, &queued)
	command.CommandID, command.EditRunID, command.Text = app.ID(), queued.ID, "after edit"
	f.request("POST", "/messages", command, 200, &queued)
	command.CommandID, command.EditRunID, command.Text = app.ID(), "", "remove me"
	f.request("POST", "/messages", command, 200, &removed)
	f.request("POST", "/runs/"+removed.ID+"/queue", map[string]string{"action": "remove"}, 200, nil)
	f.request("POST", "/runs/"+first.ID+"/stop", map[string]bool{}, 200, nil)
	f.wait(first.ID, "interrupted")
	time.Sleep(100 * time.Millisecond)
	if run := f.wait(queued.ID, "queued"); run.Input != "after edit" {
		t.Fatal("edit not persisted")
	}
	// The same database reopens with the queue intact and still paused.
	dir := f.a.Store.Dir
	if err := f.a.Close(); err != nil {
		t.Fatal(err)
	}
	f.s.HTTP.Close()
	// Model an accepted Topic whose process had not started when the backend
	// stopped. It must remain visible and paused independently of the main queue.
	db, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	topicSession, err := store.Get[model.Session](ctx, db.DB, "SELECT data FROM sessions WHERE id=?", first.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	topicSession.ID, topicSession.Kind, topicSession.NativeID = app.ID(), "topic", ""
	topicSession.QueuePaused = false
	topic := model.Run{ID: app.ID(), ChatID: chat.ID, AgentID: chat.AgentID, SessionID: topicSession.ID, Operation: "topic", Input: "accepted topic", Status: "queued", Selection: first.Selection, Items: []model.Item{}, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	err = db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", topicSession.ID, chat.ID, "topic", store.JSON(topicSession)); err != nil {
			return err
		}
		return store.InsertRun(tx, &topic, app.ID(), "accepted-topic")
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := app.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	view, err := reopened.Store.View(ctx, chat.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Runs) != 2 || !view.Sessions[0].QueuePaused || !view.Sessions[1].QueuePaused || reopened.RunningCount() != 0 {
		t.Fatal("restart replayed queued work", view)
	}
	if view.Entries[1].Kind != "topic" || view.Entries[1].ReplyCount != 0 || view.Runs[1].Status != "queued" {
		t.Fatal("accepted topic disappeared on restart", view)
	}
	if err := reopened.ResumeQueue(ctx, queued.SessionID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		run, err := store.Get[model.Run](ctx, reopened.Store.DB, "SELECT data FROM runs WHERE id=?", queued.ID)
		if err != nil {
			t.Fatal(err)
		}
		if run.Status == "completed" {
			pending, err := store.Get[model.Run](ctx, reopened.Store.DB, "SELECT data FROM runs WHERE id=?", topic.ID)
			if err != nil || pending.Status != "queued" {
				t.Fatal("resuming main also resumed the topic", pending, err)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("resumed queue did not finish")
}

func TestSteerCompletionRaceAndDisconnect(t *testing.T) {
	for _, marker := range []string{"[finish-on-steer]", "[disconnect-steer]"} {
		t.Run(marker, func(t *testing.T) {
			f := newFixture(t)
			chat := f.chat(f.agent("codex"))
			first := f.send(chat.ID, "main", "", marker)
			f.wait(first.ID, "running")
			var queued model.Run
			f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "ordinary follow-up", Delivery: "queue"}, 200, &queued)
			var steer model.Run
			command := model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "follow-up", Delivery: "steer"}
			f.request("POST", "/messages", command, 200, &steer)
			if marker == "[finish-on-steer]" {
				f.wait(first.ID, "completed")
				f.wait(steer.ID, "completed")
				f.wait(queued.ID, "completed")
			} else {
				f.wait(first.ID, "unknown")
				delivered := f.wait(steer.ID, "steered")
				if delivered.Error == "" {
					t.Fatal("ambiguous delivery was reported as confirmed")
				}
				f.wait(queued.ID, "queued")
				var view model.ChatView
				f.request("GET", "/chats/"+chat.ID, nil, 200, &view)
				if !view.Sessions[0].QueuePaused {
					t.Fatal("unknown execution did not pause its queue")
				}
			}
			var retry model.Run
			f.request("POST", "/messages", command, 200, &retry)
			if retry.ID != steer.ID {
				t.Fatal("retried steer was duplicated")
			}
		})
	}
}

func TestQueuedMainCanStartIndependentTopic(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(f.agent("codex"))
	main := f.send(chat.ID, "main", "", "[hang] main")
	f.wait(main.ID, "running")
	var first, second, changed model.Run
	command := model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "[hang] become topic", Delivery: "queue"}
	f.request("POST", "/messages", command, 200, &first)
	command.CommandID, command.Text = app.ID(), "stay in main"
	f.request("POST", "/messages", command, 200, &second)
	command.CommandID, command.EditRunID, command.Operation, command.Text = app.ID(), first.ID, "topic", first.Input
	f.request("POST", "/messages", command, 200, &changed)
	if changed.ID != first.ID || changed.Sequence != first.Sequence || changed.SessionID == main.SessionID || changed.Operation != "topic" {
		t.Fatal("queued Chat did not become a Topic", changed)
	}
	f.wait(first.ID, "running")
	f.wait(second.ID, "queued")
	f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "reply", SessionID: changed.SessionID, Text: "finish topic", Delivery: "steer"}, 200, nil)
	f.wait(first.ID, "completed")
	f.wait(main.ID, "running")
	f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "finish main", Delivery: "steer"}, 200, nil)
	f.wait(main.ID, "completed")
	f.wait(second.ID, "completed")
	var view model.ChatView
	f.request("GET", "/chats/"+chat.ID, nil, 200, &view)
	if len(view.Entries) != 3 || view.Entries[1].Kind != "topic" || view.Entries[2].Kind != "main" {
		t.Fatal("queue routed to the wrong conversations", view.Entries)
	}
	command.CommandID = app.ID()
	f.request("POST", "/messages", command, 409, nil)
}

func TestQueuedTopicReplyCanBranchIntoNewTopicWithSourceReference(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(f.agent("codex"))
	topic := f.send(chat.ID, "topic", "", "[hang] Architecture review topic")
	f.wait(topic.ID, "running")

	attachment := f.upload(chat.ID, "spec.txt", []byte("parallel spec"))
	quote := &model.MessageQuote{RunID: topic.ID, Role: "user"}
	var first, second, branched model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID:     app.ID(),
		ChatID:        chat.ID,
		Operation:     "reply",
		SessionID:     topic.SessionID,
		Delivery:      "queue",
		Text:          "[wire] Parallel follow-up task",
		AttachmentIDs: []string{attachment.ID},
		Quote:         quote,
	}, 200, &first)
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(),
		ChatID:    chat.ID,
		Operation: "reply",
		SessionID: topic.SessionID,
		Delivery:  "queue",
		Text:      "stay in original topic",
	}, 200, &second)

	f.request("POST", "/messages", model.SendInput{
		CommandID:       app.ID(),
		ChatID:          chat.ID,
		EditRunID:       first.ID,
		Operation:       "topic",
		ReferenceSource: true,
		Text:            first.Input,
		Selection:       &first.Selection,
		AttachmentIDs:   []string{attachment.ID},
		References:      first.References,
		Quote:           first.Quote,
	}, 200, &branched)

	if branched.ID != first.ID || branched.Sequence != first.Sequence || branched.SessionID == topic.SessionID || branched.Operation != "topic" {
		t.Fatalf("queued reply did not branch into a new Topic: %+v", branched)
	}
	if branched.Input != first.Input {
		t.Fatalf("branched topic mutated input text: got %q want %q", branched.Input, first.Input)
	}
	if len(branched.Attachments) != 1 || branched.Attachments[0].ID != attachment.ID {
		t.Fatalf("branched topic lost attachments: %+v", branched.Attachments)
	}
	if branched.Quote == nil || branched.Quote.RunID != topic.ID {
		t.Fatalf("branched topic lost quote: %+v", branched.Quote)
	}
	if len(branched.References) != 1 || branched.References[0].Kind != "topic" || branched.References[0].ID != topic.SessionID || branched.References[0].Start != nil || branched.References[0].End != nil || !strings.Contains(branched.References[0].Name, "Architecture review topic") {
		t.Fatalf("branched topic missing expected trailing topic reference: %+v", branched.References)
	}

	done := f.wait(branched.ID, "completed")
	var wire struct{ Input string }
	if err := json.Unmarshal([]byte(strings.TrimPrefix(done.Items[0].Text, "wire:")), &wire); err != nil {
		t.Fatalf("failed to decode wire receipt: %v", err)
	}
	if !strings.Contains(wire.Input, "run `lever context read --target "+topic.SessionID+"`") {
		t.Fatalf("provider input missing source topic reference instruction: %q", wire.Input)
	}

	// Verify the new Topic can read the live source Topic dialogue while the source Topic is still running.
	readPayload, err := json.Marshal([]historyCall{{Name: "read_chat_context", Arguments: map[string]any{"target": topic.SessionID}}})
	if err != nil {
		t.Fatal(err)
	}
	var third, branchedContext model.Run
	existingRef := model.Reference{Kind: "topic", ID: topic.SessionID, Name: "Already referenced"}
	f.request("POST", "/messages", model.SendInput{
		CommandID:  app.ID(),
		ChatID:     chat.ID,
		Operation:  "reply",
		SessionID:  topic.SessionID,
		Delivery:   "queue",
		Text:       "[chat-context] " + string(readPayload),
		References: []model.Reference{existingRef},
	}, 200, &third)
	f.request("POST", "/messages", model.SendInput{
		CommandID:       app.ID(),
		ChatID:          chat.ID,
		EditRunID:       third.ID,
		Operation:       "topic",
		ReferenceSource: true,
		Text:            third.Input,
		Selection:       &third.Selection,
		References:      third.References,
	}, 200, &branchedContext)
	if len(branchedContext.References) != 1 {
		t.Fatalf("duplicate source topic reference was added: %+v", branchedContext.References)
	}
	contextDone := f.wait(branchedContext.ID, "completed")
	var receipt struct {
		Results []historyResult
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(contextDone.Items[0].Text, "context:")), &receipt); err != nil {
		t.Fatalf("failed to decode context receipt: %v", err)
	}
	if len(receipt.Results) != 1 || len(receipt.Results[0].Body.Messages) == 0 || receipt.Results[0].Body.Messages[0].Text != topic.Input {
		t.Fatalf("branched topic could not read source topic dialogue: %+v", receipt.Results)
	}

	// Original topic stays running and its remaining queued reply stays queued until it finishes.
	f.wait(topic.ID, "running")
	f.wait(second.ID, "queued")
	f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "reply", SessionID: topic.SessionID, Delivery: "steer", Text: "finish original"}, 200, nil)
	f.wait(topic.ID, "completed")
	f.wait(second.ID, "completed")
}

func TestQueuedMainCanBranchIntoNewTopicWithChatReference(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(f.agent("claude"))
	seed := f.wait(f.send(chat.ID, "main", "", "Main rollout discussion").ID, "completed")
	main := f.send(chat.ID, "main", "", "[hang] keep main busy")
	f.wait(main.ID, "running")

	var queued, branched model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(),
		ChatID:    chat.ID,
		Operation: "main",
		Delivery:  "queue",
		Text:      "[wire] Parallel investigation from main",
	}, 200, &queued)

	f.request("POST", "/messages", model.SendInput{
		CommandID:       app.ID(),
		ChatID:          chat.ID,
		EditRunID:       queued.ID,
		Operation:       "topic",
		ReferenceSource: true,
		Text:            queued.Input,
		Selection:       &queued.Selection,
	}, 200, &branched)

	if branched.SessionID == seed.SessionID || branched.Operation != "topic" {
		t.Fatalf("queued main message did not branch into a new Topic: %+v", branched)
	}
	if len(branched.References) != 1 || branched.References[0].Kind != "chat" || branched.References[0].ID != main.SessionID || branched.References[0].Name != "Main rollout discussion" {
		t.Fatalf("branched topic missing expected chat reference: %+v", branched.References)
	}
	done := f.wait(branched.ID, "completed")
	var wire struct{ Input string }
	if err := json.Unmarshal([]byte(strings.TrimPrefix(done.Items[0].Text, "wire:")), &wire); err != nil {
		t.Fatalf("failed to decode wire receipt: %v", err)
	}
	if !strings.Contains(wire.Input, "run `lever context read --target "+main.SessionID+"`") {
		t.Fatalf("provider input missing source chat reference instruction: %q", wire.Input)
	}

	f.wait(main.ID, "running")
	f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Delivery: "steer", Text: "finish main"}, 200, nil)
	f.wait(main.ID, "completed")
}

func TestQueuedBranchReferenceValidationAndRuntimeMCPCapability(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(f.agent("codex"))

	// ReferenceSource requires EditRunID and Operation=="topic".
	f.request("POST", "/messages", model.SendInput{
		CommandID:       app.ID(),
		ChatID:          chat.ID,
		Operation:       "topic",
		ReferenceSource: true,
		Text:            "invalid without editRunId",
	}, 400, nil)
	f.request("POST", "/messages", model.SendInput{
		CommandID:       app.ID(),
		ChatID:          chat.ID,
		EditRunID:       "missing",
		Operation:       "main",
		ReferenceSource: true,
		Text:            "invalid operation",
	}, 400, nil)

	// A runtime without MCP support rejects branching with source reference and preserves the queued message.
	pi := f.piAgent()
	limitedConfig := model.Provider{PluginID: "lever.pi", ContributionID: "pi", Type: "pi", Name: "Pi without tools", Command: "pi", Args: []string{"--no-tools"}, Enabled: true}
	f.request("POST", "/providers", limitedConfig, 200, &limitedConfig)
	limited := pi
	limited.ID = ""
	limited.Name = "Limited Pi"
	limited.Profile.Provider = limitedConfig.ID
	f.request("POST", "/agents", limited, 200, &limited)

	limitedChat := f.chat(limited)
	topic := f.send(limitedChat.ID, "topic", "", "[hang] Limited topic")
	f.wait(topic.ID, "running")
	var queued model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(),
		ChatID:    limitedChat.ID,
		Operation: "reply",
		SessionID: topic.SessionID,
		Delivery:  "queue",
		Text:      "queued on limited runtime",
	}, 200, &queued)

	var rejected map[string]string
	f.request("POST", "/messages", model.SendInput{
		CommandID:       app.ID(),
		ChatID:          limitedChat.ID,
		EditRunID:       queued.ID,
		Operation:       "topic",
		ReferenceSource: true,
		Text:            queued.Input,
		Selection:       &queued.Selection,
	}, 400, &rejected)
	if !strings.Contains(rejected["error"], "MCP support") {
		t.Fatalf("expected MCP capability error, got: %+v", rejected)
	}
	// Queued message remains intact in its original Topic.
	f.wait(queued.ID, "queued")
	f.request("POST", "/runs/"+topic.ID+"/stop", nil, 200, nil)
	f.wait(topic.ID, "interrupted")
}
