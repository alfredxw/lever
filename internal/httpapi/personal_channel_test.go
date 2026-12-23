package httpapi_test

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/model"
)

func TestPersonalChannelOwnerRouting(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX stdio fixture")
	}
	f := newFixture(t)
	first, second := f.agent("codex"), f.agent("claude")
	first.Profile.Model = "gpt-test"
	f.request("PUT", "/agents/"+first.ID, first, 200, &first)
	dir := t.TempDir()
	write := func(name, contents string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), mode); err != nil {
			t.Fatal(err)
		}
	}
	manifest := `{"manifestVersion":1,"id":"example.personal","name":"Personal","version":"1","contributes":{"channels":[{"id":"personal","name":"Personal","driver":"personal-stdio-v1","command":"bridge"}]}}`
	write("lever-plugin.json", manifest, 0600)
	write("bridge", `#!/bin/sh
set -eu
printf '%s\n' started >> starts
mkdir -p "$LEVER_CHANNEL_CACHE"
if test ! -f "$LEVER_CHANNEL_CACHE/prepared"; then
  touch "$LEVER_CHANNEL_CACHE/prepared"
  sleep 60 &
  printf '%s\n' "$!" > setup-child
  printf '%s\n' '{"event":"connecting","phase":"preparing"}'
  wait
fi
printf '%s\n' '{"event":"online","account":"100","region":"feishu"}'
while test ! -f ready; do sleep .02; done
# The inbox is prepared before reconnect. Stamp live pushes when emitting them.
sed "s/\"created\":0/\"created\":$(date +%s)/" inbox
while IFS= read -r input; do
  printf '%s\n' "$input" >> calls
  id=$(printf '%s\n' "$input" | sed 's/.*"id":"\([^"]*\)".*/\1/')
  case "$input" in
    *'"method":"context"'*'"message":"105"'*) (while test ! -f release; do sleep .02; done; printf '{"id":"%s","status":"ok","text":"slow history"}\n' "$id") & ;;
    *'"method":"reply"'*'"message":"108"'*) printf '{"id":"%s","status":"unknown"}\n' "$id";;
    *'"method":"react"'*'"message":"108"'*) printf '{"id":"%s","status":"failed"}\n' "$id";;
    *) printf '{"id":"%s","status":"ok","text":"fixture context","remoteId":"911"}\n' "$id";;
  esac
done
`, 0700)
	var manifestInput json.RawMessage = []byte(manifest)
	f.request("POST", "/plugins", map[string]any{"manifest": manifestInput}, 400, nil)
	var installed model.Plugin
	f.request("POST", "/plugins", map[string]string{"directory": dir}, 200, &installed)
	path := "/plugins/" + installed.ID + "/channel"
	var view model.PersonalChannelView
	f.request("GET", path, nil, 200, &view)
	if view.State != "signedOut" || view.Settings.ChatMode != model.PersonalChannelChatSingle || view.Settings.ContextLimit != 20 || !view.Settings.ThreadReply {
		t.Fatal(view)
	}
	if _, err := os.Stat(filepath.Join(dir, "starts")); !os.IsNotExist(err) {
		t.Fatal("installation executed the adapter")
	}
	route := model.PersonalChannelRoute{AgentID: first.ID, Commands: []string{"/审查", "/ai"}, Enabled: true}
	settings := view.Settings
	settings.Routes = []model.PersonalChannelRoute{route, {AgentID: second.ID, Commands: []string{"/AI"}, Enabled: true}}
	f.request("PUT", path, settings, 400, nil)
	settings.Routes[1].Commands = []string{"/abc"}
	settings.ChatMode = "invalid"
	f.request("PUT", path, settings, 400, nil)
	settings.ChatMode = model.PersonalChannelChatSingle
	settings.Prompt = strings.Repeat("字", 4001)
	f.request("PUT", path, settings, 400, nil)
	settings.Prompt = "Keep replies short."
	settings.Routes[0].Selection = &model.Selection{Provider: "missing"}
	f.request("PUT", path, settings, 400, nil)
	settings.Routes[0].Selection = &model.Selection{Provider: "codex", Permission: "full_access"}
	f.request("PUT", path, settings, 400, nil)
	first.Profile.Permission = "read_only"
	f.request("PUT", "/agents/"+first.ID, first, 200, &first)
	settings.Routes[0].Selection = &model.Selection{Provider: "claude", Model: "claude-review"}
	f.request("PUT", path, settings, 200, nil)
	first.Profile.Permission = "ask"
	f.request("PUT", "/agents/"+first.ID, first, 200, &first)
	settings.Routes[0].Selection = nil
	settings.ChatIDs, settings.Reaction = []string{"300", "400"}, "THUMBSUP"
	f.request("PUT", path, settings, 200, nil)
	f.request("POST", path+"/connect", map[string]string{}, 409, nil)
	f.request("POST", path+"/login", map[string]string{"region": "feishu"}, 200, nil)
	waitUntil := func(description string, condition func() bool) {
		t.Helper()
		end := time.Now().Add(15 * time.Second)
		for time.Now().Before(end) {
			if condition() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal(description)
	}
	waitUntil("setup did not report progress", func() bool {
		f.request("GET", path, nil, 200, &view)
		return view.State == "preparing"
	})
	pid, err := os.ReadFile(filepath.Join(dir, "setup-child"))
	if err != nil {
		t.Fatal(err)
	}
	f.request("POST", path+"/logout", map[string]string{}, 200, nil)
	waitUntil("cancelling setup left a child process running", func() bool {
		return exec.Command("kill", "-0", strings.TrimSpace(string(pid))).Run() != nil
	})
	f.request("POST", path+"/login", map[string]string{"region": "feishu"}, 200, nil)
	waitUntil("account did not connect", func() bool {
		f.request("GET", path, nil, 200, &view)
		return view.State == "online" && view.Account == "100"
	})
	event := func(id, sender, chat, text, kind, thread, parent string) string {
		data, err := json.Marshal(map[string]any{"event": "message", "message": map[string]any{
			"id": id, "sender": sender, "chat": chat, "chatName": map[string]string{"300": "研发群", "400": "张三"}[chat],
			"text": text, "kind": kind, "thread": thread, "parent": parent, "created": 0,
		}})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	write("inbox", strings.Join([]string{
		event("101", "999", "300", "/ai spoof", "group", "", ""), event("102", "100", "900", "/ai scope", "group", "", ""),
		event("103", "100", "300", "/aim not a command", "group", "", ""), event("104", "100", "300", "quoted /ai", "group", "", ""),
		event("105", "100", "300", "/AI [wire] first", "group", "", ""), event("105", "100", "300", "/AI [wire] first", "group", "", ""),
		event("106", "100", "300", "/审查 second", "group", "105", "105"), event("107", "100", "300", "/abc third", "group", "105", "105"),
		event("108", "100", "400", "/ai fourth", "dm", "", ""),
	}, "\n")+"\n", 0600)
	write("ready", "", 0600)
	waitUntil("receipt waited for slow context", func() bool {
		data, _ := os.ReadFile(filepath.Join(dir, "calls"))
		return strings.Contains(string(data), `"method":"react","message":"105"`) && strings.Contains(string(data), `"method":"context","message":"105"`)
	})
	var status string
	var firstRunID string
	if err := f.a.Store.DB.QueryRow("SELECT r.id,r.status FROM runs r JOIN channel_deliveries d ON r.id=d.run_id WHERE d.message_id='105'").Scan(&firstRunID, &status); err != nil || status != "queued" {
		t.Fatalf("reaction must follow durable acceptance but not context: %q %v", status, err)
	}
	var overview model.Overview
	countRuns := func() int {
		var count int
		if err := f.a.Store.DB.QueryRow("SELECT COUNT(*) FROM runs").Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	waitUntil("the commands were not accepted", func() bool { return countRuns() == 4 })
	f.request("GET", "/overview", nil, 200, &overview)
	queuedIndex := slices.IndexFunc(overview.Runs, func(run model.Run) bool { return run.ID == firstRunID })
	if queuedIndex < 0 || overview.Runs[queuedIndex].Channel == nil {
		t.Fatal("overview did not identify a queued channel turn")
	}
	f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: overview.Runs[queuedIndex].ChatID,
		EditRunID: firstRunID, Operation: "main", Text: "attempt to edit a queued instruction"}, 409, nil)
	settings.Prompt = "Reply in Chinese."
	settings.Routes[0].Selection = &model.Selection{Provider: "claude", Model: "claude-review", Effort: "high", Fast: true}
	f.request("PUT", path, settings, 200, nil)
	write("release", "", 0600)
	waitUntil("answers were not routed", func() bool {
		var count int
		err := f.a.Store.DB.QueryRow("SELECT count(*) FROM channel_deliveries WHERE part='answer' AND status IN ('sent','unknown')").Scan(&count)
		return err == nil && count == 4
	})
	f.request("GET", "/overview", nil, 200, &overview)
	if countRuns() != 4 || len(overview.Chats) != 2 {
		t.Fatalf("expected four accepted turns in two per-agent chats; got %d / %d", countRuns(), len(overview.Chats))
	}
	var sessionCount int
	if err := f.a.Store.DB.QueryRow("SELECT COUNT(*) FROM sessions WHERE kind='topic'").Scan(&sessionCount); err != nil || sessionCount != 3 {
		t.Fatalf("expected three isolated topic sessions; got %d (%v)", sessionCount, err)
	}
	var firstInput, firstContext string
	if err := f.a.Store.DB.QueryRow("SELECT json_extract(r.data,'$.input'),COALESCE(json_extract(r.data,'$.channelContext'),'') FROM runs r JOIN channel_deliveries d ON r.id=d.run_id WHERE d.message_id='105'").Scan(&firstInput, &firstContext); err != nil || strings.Contains(firstInput, "slow history") || !strings.Contains(firstContext, "slow history") {
		t.Fatalf("expected context separated from visible input: input=%q context=%q err=%v", firstInput, firstContext, err)
	}
	checkWire := func(run model.Run, customPrompt string, channelTurn bool) {
		t.Helper()
		var receipt struct{ Input, Instructions, Model, Effort string }
		for _, item := range run.Items {
			if wire, ok := strings.CutPrefix(item.Text, "wire:"); ok {
				if err := json.Unmarshal([]byte(wire), &receipt); err != nil {
					t.Fatal(err)
				}
			}
		}
		if receipt.Instructions != first.Profile.Instructions ||
			receipt.Model != run.Selection.Model || (run.Selection.Effort != "" && receipt.Effort != run.Selection.Effort) {
			t.Fatalf("incorrect runtime prompt or model for %s: %+v", run.ID, receipt)
		}
		if !channelTurn {
			if run.ChannelPrompt != "" || strings.Contains(receipt.Input, "<channel-instructions>") {
				t.Fatalf("channel prompt leaked into local turn %s: prompt=%q input=%q", run.ID, run.ChannelPrompt, receipt.Input)
			}
			return
		}
		if !strings.Contains(run.ChannelPrompt, "自动以当前用户账号直接发送到该") ||
			!strings.Contains(receipt.Input, "<channel-instructions>\n"+run.ChannelPrompt+"\n</channel-instructions>") ||
			strings.Contains(receipt.Instructions, run.ChannelPrompt) ||
			strings.Contains(run.Input, run.ChannelPrompt) {
			t.Fatalf("missing built-in channel delivery prompt for %s: prompt=%q receipt=%+v", run.ID, run.ChannelPrompt, receipt)
		}
		if customPrompt != "" {
			if !strings.HasSuffix(run.ChannelPrompt, "\n\n"+customPrompt) ||
				strings.Contains(receipt.Instructions, customPrompt) ||
				strings.Contains(run.Input, customPrompt) {
				t.Fatalf("missing custom channel prompt %q for %s: prompt=%q", customPrompt, run.ID, run.ChannelPrompt)
			}
		} else if strings.Contains(run.ChannelPrompt, "\n\n") {
			t.Fatalf("unexpected custom channel prompt retained for %s: %q", run.ID, run.ChannelPrompt)
		}
	}
	deliveredRun := func(message string) model.Run {
		t.Helper()
		var id string
		if err := f.a.Store.DB.QueryRow("SELECT run_id FROM channel_deliveries WHERE part='answer' AND message_id=?", message).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return f.wait(id, "completed")
	}
	original := deliveredRun("105")
	checkWire(original, "Keep replies short.", true)
	if strings.Contains(original.ChannelPrompt, "Reply in Chinese.") {
		t.Fatalf("queued channel turn picked up later prompt update: %q", original.ChannelPrompt)
	}
	if err := f.a.Store.DB.QueryRow("SELECT reaction_status FROM personal_channel_turns WHERE run_id=?", original.ID).Scan(&status); err != nil || status != "ok" {
		t.Fatal("missing confirmed reaction", status, err)
	}
	for _, chat := range overview.Chats {
		if chat.Channel != "" || chat.Source != "user" {
			t.Fatalf("expected canonical user main Chat without channel binding, got %+v", chat)
		}
	}
	var origSess model.SessionView
	f.request("GET", "/sessions/"+original.SessionID, nil, 200, &origSess)
	if origSess.Session.Kind != "topic" || origSess.Session.Source != "channel" || origSess.Session.Channel == nil || origSess.Session.Channel.Channel != installed.ID {
		t.Fatalf("expected channel metadata on Topic session, got %+v", origSess.Session)
	}
	f.request("GET", path, nil, 200, &view)
	if view.Last == nil || view.Last.Status != "unknown" || view.Last.AgentID != first.ID ||
		view.Last.SessionID == "" || view.Last.RunID == "" || !view.Last.Topic || view.Last.ChatName != "张三" ||
		view.Last.RunStatus != "completed" || view.Last.Selection.Model != "gpt-test" || !view.Last.ContextReady ||
		view.Last.Reaction != "THUMBSUP" || view.Last.ReactionStatus != "failed" {
		t.Fatal(view.Last)
	}
	file, err := os.Open(filepath.Join(dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	counts := map[string]int{}
	for lines := bufio.NewScanner(file); lines.Scan(); {
		var call struct{ Method, Message, Chat, Thread, Reaction, Text string }
		if err := json.Unmarshal(lines.Bytes(), &call); err != nil {
			t.Fatal(err)
		}
		counts[call.Method]++
		if call.Method == "react" && call.Reaction != "THUMBSUP" {
			t.Fatal(call)
		}
		if call.Method == "reply" && (call.Chat == "300" && call.Thread != "105" || call.Chat == "400" && call.Thread != "" || !strings.Contains(call.Text, "AI · Test")) {
			t.Fatal(call)
		}
	}
	if counts["react"] != 4 || counts["reply"] != 4 || counts["context"] != 4 {
		t.Fatal(counts)
	}
	var unknownRun string
	if err := f.a.Store.DB.QueryRow("SELECT run_id FROM channel_deliveries WHERE status='unknown'").Scan(&unknownRun); err != nil {
		t.Fatal(err)
	}
	f.request("POST", "/runs/"+unknownRun+"/channel-reply/retry", map[string]string{}, 409, nil)
	f.request("POST", path+"/pause", map[string]string{}, 200, nil)
	settings.ThreadReply, settings.Reaction, settings.ContextLimit = false, "", 0
	f.request("PUT", path, settings, 200, nil)
	write("inbox", strings.Join([]string{
		event("105", "100", "300", "/AI [wire] first", "group", "", ""),
		event("109", "100", "300", "/ai quote", "group", "", "911"),
		event("110", "100", "300", "/ai [wire] thread", "group", "105", "106"),
	}, "\n")+"\n", 0600)
	f.request("POST", path+"/connect", map[string]string{}, 200, nil)
	waitUntil("direct reply or thread follow-up not delivered", func() bool {
		var count int
		err := f.a.Store.DB.QueryRow("SELECT count(*) FROM channel_deliveries WHERE status='sent'").Scan(&count)
		return err == nil && count == 5
	})
	var directThread string
	if err := f.a.Store.DB.QueryRow("SELECT t.thread FROM personal_channel_turns t JOIN channel_deliveries d ON d.run_id=t.run_id WHERE d.message_id='109'").Scan(&directThread); err != nil || directThread != "" {
		t.Fatalf("direct reply opened a thread: %q %v", directThread, err)
	}
	f.request("GET", "/overview", nil, 200, &overview)
	if countRuns() != 6 || len(overview.Chats) != 2 {
		t.Fatal("replay was not idempotent or follow-up lost its conversation")
	}
	switched := deliveredRun("110")
	if switched.SessionID != original.SessionID || switched.Selection.Provider != "claude" ||
		switched.Selection.Model != "claude-review" || switched.Selection.Permission != "ask" || !switched.Selection.Fast {
		t.Fatal("channel override did not reach the existing thread", switched.Selection)
	}
	checkWire(switched, settings.Prompt, true)
	direct := f.wait(f.send(f.chat(first).ID, "main", "", "[wire] desktop").ID, "completed")
	checkWire(direct, "", false)
	if direct.Selection.Provider != "codex" || direct.Selection.Model != "gpt-test" || strings.Contains(direct.Items[0].Text, settings.Prompt) {
		t.Fatal("channel settings leaked into a desktop conversation")
	}
	f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: switched.ChatID, SessionID: switched.SessionID,
		ReplaceRunID: switched.ID, Operation: "reply", Text: "attempt to replace a delivered instruction"}, 409, nil)
	continued := f.wait(f.send(switched.ChatID, "reply", switched.SessionID, "[wire] continue from Lever").ID, "completed")
	checkWire(continued, "", false)
	if continued.SessionID != switched.SessionID || continued.Handoff {
		t.Fatal("the Lever follow-up did not resume the channel conversation", continued)
	}
	var outbound bool
	if err := f.a.Store.DB.QueryRow("SELECT EXISTS(SELECT 1 FROM channel_deliveries WHERE run_id=?)", continued.ID).Scan(&outbound); err != nil || outbound {
		t.Fatal("the Lever follow-up must not be delivered to the channel", outbound, err)
	}
	f.request("POST", path+"/pause", map[string]string{}, 200, nil)
	settings.Routes[0].Selection, settings.Prompt = nil, ""
	f.request("PUT", path, settings, 200, nil)
	write("inbox", event("111", "100", "300", "/ai [wire] follow profile", "group", "105", "110")+"\n", 0600)
	f.request("POST", path+"/connect", map[string]string{}, 200, nil)
	waitUntil("follow-profile turn was not delivered", func() bool {
		f.request("GET", path, nil, 200, &view)
		return view.Last != nil && view.Last.Status == "sent" && view.Last.Selection.Provider == "codex" && view.Last.ReactionStatus == "off"
	})
	inherited := deliveredRun("111")
	if inherited.SessionID != switched.SessionID || !inherited.Handoff || inherited.Selection.Model != first.Profile.Model {
		t.Fatal("returning to the profile lost the thread or retained the override")
	}
	checkWire(inherited, "", true)
	if view.Settings.Prompt != "" {
		t.Fatalf("built-in delivery prompt leaked into saved settings: %q", view.Settings.Prompt)
	}
	f.request("POST", path+"/pause", map[string]string{}, 200, nil)
	write("inbox", event("112", "100", "300", "/ai [hang]", "group", "105", "111")+"\n", 0600)
	f.request("POST", path+"/connect", map[string]string{}, 200, nil)
	var activeID string
	waitUntil("channel turn did not start", func() bool {
		return f.a.Store.DB.QueryRow("SELECT r.id FROM runs r JOIN channel_deliveries d ON r.id=d.run_id WHERE d.message_id='112' AND r.status='running'").Scan(&activeID) == nil
	})
	f.waitNative(inherited.SessionID)
	f.request("GET", "/overview", nil, 200, &overview)
	if !slices.ContainsFunc(overview.Runs, func(run model.Run) bool { return run.ID == activeID && run.Channel != nil }) {
		t.Fatal("overview did not identify the active channel turn")
	}
	followUp := model.SendInput{CommandID: app.ID(), ChatID: inherited.ChatID, SessionID: inherited.SessionID, Operation: "reply", Text: "Lever-only follow-up", Delivery: "steer"}
	f.request("POST", "/messages", followUp, 409, nil)
	followUp.CommandID, followUp.Delivery = app.ID(), "queue"
	var local model.Run
	f.request("POST", "/messages", followUp, 200, &local)
	f.wait(local.ID, "queued")
	f.request("POST", "/runs/"+local.ID+"/queue", map[string]string{"action": "send"}, 409, nil)
	f.request("POST", "/runs/"+activeID+"/stop", map[string]string{}, 200, nil)
	f.wait(activeID, "interrupted")
	f.request("POST", "/runs/"+activeID+"/retry", map[string]string{"commandId": app.ID()}, 409, nil)
	f.request("POST", "/sessions/"+inherited.SessionID+"/queue/resume", map[string]string{}, 200, nil)
	f.wait(local.ID, "completed")
	f.request("POST", path+"/pause", map[string]string{}, 200, nil)
	if _, err := f.a.Store.DB.Exec("UPDATE channel_deliveries SET status='failed' WHERE message_id='109'"); err != nil {
		t.Fatal(err)
	}
	f.request("POST", path+"/logout", map[string]string{}, 200, nil)
	if err := f.a.Store.DB.QueryRow("SELECT status FROM channel_deliveries WHERE message_id='109'").Scan(&status); err != nil || status != "cancelled" {
		t.Fatal("sign-out did not revoke the old delivery", status, err)
	}
	f.request("GET", path, nil, 200, &view)
	if view.State != "signedOut" {
		t.Fatal(view)
	}
	f.request("DELETE", "/plugins/"+installed.ID, nil, 200, nil)
	f.request("GET", path, nil, 404, nil)
}

func TestPersonalChannelChatModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX stdio fixture")
	}
	f := newFixture(t)
	agent := f.agent("codex")
	dir := t.TempDir()
	write := func(name, contents string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), mode); err != nil {
			t.Fatal(err)
		}
	}
	manifest := `{"manifestVersion":1,"id":"example.personal-modes","name":"Larkx","version":"1","contributes":{"channels":[{"id":"personal","name":"Larkx","driver":"personal-stdio-v1","command":"bridge"}]}}`
	write("lever-plugin.json", manifest, 0600)
	write("account", "100", 0600)
	write("bridge", `#!/bin/sh
set -eu
acct=$(cat account)
printf '{"event":"online","account":"%s","region":"feishu"}\n' "$acct"
if test -f inbox; then
  sed "s/\"created\":0/\"created\":$(date +%s)/" inbox
fi
while IFS= read -r input; do
  id=$(printf '%s\n' "$input" | sed 's/.*"id":"\([^"]*\)".*/\1/')
  printf '{"id":"%s","status":"ok","remoteId":"999"}\n' "$id"
done
`, 0700)
	var installed model.Plugin
	f.request("POST", "/plugins", map[string]string{"directory": dir}, 200, &installed)
	path := "/plugins/" + installed.ID + "/channel"
	var view model.PersonalChannelView
	f.request("GET", path, nil, 200, &view)
	settings := view.Settings
	settings.ContextLimit = 0
	settings.Routes = []model.PersonalChannelRoute{{AgentID: agent.ID, Commands: []string{"/ai"}, Enabled: true}}
	f.request("PUT", path, settings, 200, nil)
	f.request("POST", path+"/login", map[string]string{"region": "feishu"}, 200, nil)

	waitUntil := func(description string, condition func() bool) {
		t.Helper()
		end := time.Now().Add(15 * time.Second)
		for time.Now().Before(end) {
			if condition() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal(description)
	}
	waitUntil("account did not connect", func() bool {
		f.request("GET", path, nil, 200, &view)
		return view.State == "online" && view.Account == "100"
	})
	event := func(id, sender, chat, chatName, text, kind, thread string) string {
		data, err := json.Marshal(map[string]any{"event": "message", "message": map[string]any{
			"id": id, "sender": sender, "chat": chat, "chatName": chatName, "text": text,
			"kind": kind, "thread": thread, "parent": "", "created": 0,
		}})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	runByMessage := func(message string) model.Run {
		t.Helper()
		var id string
		if err := f.a.Store.DB.QueryRow("SELECT run_id FROM channel_deliveries WHERE part='answer' AND message_id=?", message).Scan(&id); err != nil {
			t.Fatal(message, err)
		}
		return f.wait(id, "completed")
	}
	deliveredCount := func() int {
		var count int
		_ = f.a.Store.DB.QueryRow("SELECT count(*) FROM channel_deliveries WHERE part='answer' AND status='sent'").Scan(&count)
		return count
	}

	// 1. Default single mode:
	// - Group with ThreadReply=true: each group command opens its own Topic inside the Agent's shared Chat.
	// - DM: consecutive messages continue in the same DM Topic inside the Agent's shared Chat.
	// - Group with ThreadReply=false (direct reply): consecutive main-chat commands share one continuous Topic for that group.
	f.request("POST", path+"/pause", map[string]string{}, 200, nil)
	write("inbox", strings.Join([]string{
		event("201", "100", "300", "研发群", "/ai 排查构建失败", "group", ""),
		event("202", "100", "300", "研发群", "/ai 看下发布计划", "group", ""),
		event("203", "100", "400", "张三", "/ai 整理会议纪要", "dm", ""),
		event("204", "100", "400", "张三", "/ai 补充行动项", "dm", ""),
	}, "\n")+"\n", 0600)
	f.request("POST", path+"/connect", map[string]string{}, 200, nil)
	waitUntil("single mode turns not delivered", func() bool { return deliveredCount() == 4 })

	r201, r202, r203, r204 := runByMessage("201"), runByMessage("202"), runByMessage("203"), runByMessage("204")
	if r201.ChatID != r202.ChatID || r201.ChatID != r203.ChatID || r203.ChatID != r204.ChatID {
		t.Fatalf("single mode should share one Chat per Agent: %s %s %s %s", r201.ChatID, r202.ChatID, r203.ChatID, r204.ChatID)
	}
	if r201.SessionID == r202.SessionID || r201.SessionID == r203.SessionID || r202.SessionID == r203.SessionID {
		t.Fatalf("single mode should isolate independent threads and DM as distinct Topics: %s %s %s", r201.SessionID, r202.SessionID, r203.SessionID)
	}
	if r203.SessionID != r204.SessionID {
		t.Fatalf("DM messages should continue in the same Topic under single mode: %s vs %s", r203.SessionID, r204.SessionID)
	}
	var singleChat model.ChatView
	f.request("GET", "/chats/"+r201.ChatID, nil, 200, &singleChat)
	if singleChat.Chat.Source != "user" || singleChat.Chat.Channel != "" {
		t.Fatalf("expected canonical user main Chat, got source=%q channel=%q", singleChat.Chat.Source, singleChat.Chat.Channel)
	}
	var s201, s203 model.SessionView
	f.request("GET", "/sessions/"+r201.SessionID, nil, 200, &s201)
	f.request("GET", "/sessions/"+r203.SessionID, nil, 200, &s203)
	if s201.Session.Kind != "topic" || s201.Session.Title != "研发群 · 排查构建失败" ||
		s201.Session.Channel == nil || s201.Session.Channel.ChatName != "研发群" || s201.Session.Channel.Command != "/ai" {
		t.Fatalf("unexpected group topic metadata: %+v", s201.Session)
	}
	if s203.Session.Kind != "topic" || s203.Session.Title != "张三" ||
		s203.Session.Channel == nil || s203.Session.Channel.Kind != "dm" {
		t.Fatalf("unexpected dm topic metadata: %+v", s203.Session)
	}

	// Direct reply in a normal group keeps one continuous Topic per group in single mode.
	f.request("POST", path+"/pause", map[string]string{}, 200, nil)
	settings.ThreadReply = false
	f.request("PUT", path, settings, 200, nil)
	write("inbox", strings.Join([]string{
		event("205", "100", "301", "值班群", "/ai 直接回复第一句", "group", ""),
		event("206", "100", "301", "值班群", "/ai 直接回复第二句", "group", ""),
	}, "\n")+"\n", 0600)
	f.request("POST", path+"/connect", map[string]string{}, 200, nil)
	waitUntil("direct group continuous turns not delivered", func() bool { return deliveredCount() == 6 })

	r205, r206 := runByMessage("205"), runByMessage("206")
	if r205.ChatID != r201.ChatID || r205.SessionID != r206.SessionID {
		t.Fatalf("direct group chat should continue in one Topic inside the shared Chat: r205=(%s,%s) r206=(%s,%s)", r205.ChatID, r205.SessionID, r206.ChatID, r206.SessionID)
	}
	var s205 model.SessionView
	f.request("GET", "/sessions/"+r205.SessionID, nil, 200, &s205)
	if s205.Session.Kind != "topic" || s205.Session.Title != "值班群" {
		t.Fatalf("unexpected direct group topic metadata: %+v", s205.Session)
	}

	// 2. Even if legacy ChatMode="byChat" is saved, all personal channel turns remain unified
	// as Topics on the Agent's canonical main Chat:
	// - Explicit thread reply continues its original Topic.
	// - Group threads under ThreadReply=true create separate Topics on canonical main Chat.
	// - DM continues on the fixed continuous DM Topic inside canonical main Chat.
	f.request("POST", path+"/pause", map[string]string{}, 200, nil)
	settings.ChatMode = model.PersonalChannelChatByChat
	settings.ThreadReply = true
	f.request("PUT", path, settings, 200, nil)
	write("inbox", strings.Join([]string{
		event("207", "100", "300", "研发群", "/ai 继续追问", "group", "201"),
		event("208", "100", "300", "研发群", "/ai 新群话题一", "group", ""),
		event("209", "100", "300", "研发群", "/ai 新群话题二", "group", ""),
		event("210", "100", "400", "张三", "/ai 切到多Chat后的私聊第一句", "dm", ""),
		event("211", "100", "400", "张三", "/ai 切到多Chat后的私聊第二句", "dm", ""),
	}, "\n")+"\n", 0600)
	f.request("POST", path+"/connect", map[string]string{}, 200, nil)
	waitUntil("unified turns not delivered", func() bool { return deliveredCount() == 11 })

	r207, r208, r209, r210, r211 := runByMessage("207"), runByMessage("208"), runByMessage("209"), runByMessage("210"), runByMessage("211")
	if r207.ChatID != r201.ChatID || r207.SessionID != r201.SessionID {
		t.Fatalf("existing thread lost continuity: got (%s,%s) want (%s,%s)", r207.ChatID, r207.SessionID, r201.ChatID, r201.SessionID)
	}
	if r208.ChatID != r201.ChatID || r209.ChatID != r201.ChatID || r208.SessionID == r209.SessionID {
		t.Fatalf("group threads should share canonical main Chat with separate Topics: r208=(%s,%s) r209=(%s,%s)", r208.ChatID, r208.SessionID, r209.ChatID, r209.SessionID)
	}
	if r210.ChatID != r201.ChatID || r211.ChatID != r201.ChatID || r210.SessionID != r203.SessionID || r211.SessionID != r203.SessionID {
		t.Fatalf("DM should continue in the fixed continuous DM Topic on canonical main Chat: r210=(%s,%s) r211=(%s,%s) want (%s,%s)", r210.ChatID, r210.SessionID, r211.ChatID, r211.SessionID, r201.ChatID, r203.SessionID)
	}
	var s210 model.SessionView
	f.request("GET", "/sessions/"+r210.SessionID, nil, 200, &s210)
	if s210.Session.Kind != "topic" {
		t.Fatalf("expected DM to use topic session, got %q", s210.Session.Kind)
	}
	f.request("GET", path, nil, 200, &view)
	if view.Last == nil || !view.Last.Topic || view.Last.ChatID != r211.ChatID || view.Last.ChatName != "张三" {
		t.Fatalf("unexpected receipt for DM: %+v", view.Last)
	}

	// Direct-reply group continues on one fixed Topic inside the canonical main Chat.
	f.request("POST", path+"/pause", map[string]string{}, 200, nil)
	settings.ThreadReply = false
	f.request("PUT", path, settings, 200, nil)
	write("inbox", strings.Join([]string{
		event("212", "100", "302", "前端群", "/ai 主聊天一", "group", ""),
		event("213", "100", "302", "前端群", "/ai 主聊天二", "group", ""),
	}, "\n")+"\n", 0600)
	f.request("POST", path+"/connect", map[string]string{}, 200, nil)
	waitUntil("direct group turns not delivered", func() bool { return deliveredCount() == 13 })

	r212, r213 := runByMessage("212"), runByMessage("213")
	if r212.ChatID != r201.ChatID || r213.ChatID != r201.ChatID || r212.SessionID != r213.SessionID || r212.SessionID == r205.SessionID {
		t.Fatalf("direct group should use one dedicated Topic per group on canonical main Chat: r212=(%s,%s) r213=(%s,%s)", r212.ChatID, r212.SessionID, r213.ChatID, r213.SessionID)
	}
	var s212 model.SessionView
	f.request("GET", "/sessions/"+r212.SessionID, nil, 200, &s212)
	if s212.Session.Kind != "topic" {
		t.Fatalf("expected direct group to use topic session, got %q", s212.Session.Kind)
	}

	// 3. Switching ChatMode back to single keeps exact same Topic continuity.
	f.request("POST", path+"/pause", map[string]string{}, 200, nil)
	settings.ChatMode = model.PersonalChannelChatSingle
	settings.ThreadReply = true
	f.request("PUT", path, settings, 200, nil)
	write("inbox", strings.Join([]string{
		event("214", "100", "400", "张三", "/ai 回到单Chat继续私聊", "dm", ""),
		event("215", "100", "300", "研发群", "/ai 续聊byChat群话题", "group", "208"),
	}, "\n")+"\n", 0600)
	f.request("POST", path+"/connect", map[string]string{}, 200, nil)
	waitUntil("resumed turns not delivered", func() bool { return deliveredCount() == 15 })

	r214, r215 := runByMessage("214"), runByMessage("215")
	if r214.ChatID != r201.ChatID || r214.SessionID != r203.SessionID {
		t.Fatalf("DM should continue the fixed DM Topic: got (%s,%s) want (%s,%s)", r214.ChatID, r214.SessionID, r201.ChatID, r203.SessionID)
	}
	if r215.ChatID != r208.ChatID || r215.SessionID != r208.SessionID {
		t.Fatalf("explicit reply in thread should stay in that thread Topic: got (%s,%s) want (%s,%s)", r215.ChatID, r215.SessionID, r208.ChatID, r208.SessionID)
	}

	// 4. Switching accounts isolates continuous Topics by binding inside the Agent's canonical main Chat.
	f.request("POST", path+"/logout", map[string]string{}, 200, nil)
	write("account", "200", 0600)
	write("inbox", event("216", "200", "400", "张三", "/ai 另一个账号私聊", "dm", "")+"\n", 0600)
	f.request("POST", path+"/login", map[string]string{"region": "feishu"}, 200, nil)
	waitUntil("second account turn not delivered", func() bool { return deliveredCount() == 16 })

	r216 := runByMessage("216")
	if r216.ChatID != r201.ChatID || r216.SessionID == r203.SessionID {
		t.Fatalf("second account should use canonical main Chat with an isolated Topic per binding: r216=(%s,%s) prevDM=(%s,%s)", r216.ChatID, r216.SessionID, r201.ChatID, r203.SessionID)
	}
}

func TestPersonalChannelMultiRoutePerAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX stdio fixture")
	}
	f := newFixture(t)
	agent := f.agent("codex")
	agent.Profile.Model = "gpt-test"
	f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
	dir := t.TempDir()
	write := func(name, contents string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), mode); err != nil {
			t.Fatal(err)
		}
	}
	manifest := `{"manifestVersion":1,"id":"example.personal-multi","name":"Larkx","version":"1","contributes":{"channels":[{"id":"personal","name":"Larkx","driver":"personal-stdio-v1","command":"bridge"}]}}`
	write("lever-plugin.json", manifest, 0600)
	write("bridge", `#!/bin/sh
set -eu
printf '{"event":"online","account":"100","region":"feishu"}\n'
if test -f inbox; then
  sed "s/\"created\":0/\"created\":$(date +%s)/" inbox
fi
while IFS= read -r input; do
  id=$(printf '%s\n' "$input" | sed 's/.*"id":"\([^"]*\)".*/\1/')
  printf '{"id":"%s","status":"ok","remoteId":"999"}\n' "$id"
done
`, 0700)
	var installed model.Plugin
	f.request("POST", "/plugins", map[string]string{"directory": dir}, 200, &installed)
	path := "/plugins/" + installed.ID + "/channel"
	var view model.PersonalChannelView
	f.request("GET", path, nil, 200, &view)
	settings := view.Settings
	settings.ContextLimit = 0

	// Conflicting commands across two routes of the same Agent are rejected (even if one is disabled).
	settings.Routes = []model.PersonalChannelRoute{
		{AgentID: agent.ID, Commands: []string{"/ai"}, Enabled: true},
		{AgentID: agent.ID, Commands: []string{"/AI"}, Enabled: false},
	}
	f.request("PUT", path, settings, 400, nil)

	// Distinct commands bound to the same Agent with independent model overrides are accepted.
	settings.Routes = []model.PersonalChannelRoute{
		{AgentID: agent.ID, Commands: []string{"/ai"}, Enabled: true},
		{AgentID: agent.ID, Commands: []string{"/review"}, Enabled: true, Selection: &model.Selection{Provider: "claude", Model: "claude-review", Effort: "high"}},
		{AgentID: agent.ID, Commands: []string{"/off"}, Enabled: false},
	}
	f.request("PUT", path, settings, 200, nil)
	f.request("GET", path, nil, 200, &view)
	if len(view.Settings.Routes) != 3 {
		t.Fatalf("expected 3 saved routes for the same Agent, got %d", len(view.Settings.Routes))
	}

	event := func(id, text, thread string) string {
		data, err := json.Marshal(map[string]any{"event": "message", "message": map[string]any{
			"id": id, "sender": "100", "chat": "300", "chatName": "研发群", "text": text,
			"kind": "group", "thread": thread, "parent": "", "created": 0,
		}})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	write("inbox", strings.Join([]string{
		event("301", "/ai [wire] default model", ""),
		event("302", "/review [wire] override model", "301"),
		event("303", "/off ignored", ""),
	}, "\n")+"\n", 0600)
	f.request("POST", path+"/login", map[string]string{"region": "feishu"}, 200, nil)

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		var count int
		if err := f.a.Store.DB.QueryRow("SELECT count(*) FROM channel_deliveries WHERE part='answer' AND status='sent'").Scan(&count); err == nil && count == 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	runByMessage := func(message string) model.Run {
		t.Helper()
		var id string
		if err := f.a.Store.DB.QueryRow("SELECT run_id FROM channel_deliveries WHERE part='answer' AND message_id=?", message).Scan(&id); err != nil {
			t.Fatal(message, err)
		}
		return f.wait(id, "completed")
	}
	r301, r302 := runByMessage("301"), runByMessage("302")
	if r301.Selection.Provider != "codex" || r301.Selection.Model != "gpt-test" {
		t.Fatalf("first route should inherit Agent profile, got %+v", r301.Selection)
	}
	if r302.Selection.Provider != "claude" || r302.Selection.Model != "claude-review" || r302.Selection.Effort != "high" {
		t.Fatalf("second route should use its own model override, got %+v", r302.Selection)
	}
	if r302.ChatID != r301.ChatID || r302.SessionID != r301.SessionID {
		t.Fatalf("second route for the same Agent in the same thread should continue the Topic: r301=(%s,%s) r302=(%s,%s)", r301.ChatID, r301.SessionID, r302.ChatID, r302.SessionID)
	}
	var totalRuns int
	if err := f.a.Store.DB.QueryRow("SELECT COUNT(*) FROM runs").Scan(&totalRuns); err != nil || totalRuns != 2 {
		t.Fatalf("disabled route should not trigger a run: totalRuns=%d err=%v", totalRuns, err)
	}
}

func TestPersonalChannelImageAttachments(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX stdio fixture")
	}
	f := newFixture(t)
	agent := f.agent("codex")
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.png")
	pngBytes := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, make([]byte, 32)...)
	jpgBytes := append([]byte{0xff, 0xd8, 0xff, 0xe0}, make([]byte, 32)...)
	if err := os.WriteFile(outside, pngBytes, 0600); err != nil {
		t.Fatal(err)
	}
	write := func(name string, contents []byte, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), contents, mode); err != nil {
			t.Fatal(err)
		}
	}
	write("sample.png", pngBytes, 0600)
	write("sample.jpg", jpgBytes, 0600)
	manifest := `{"manifestVersion":1,"id":"example.personal-images","name":"Larkx","version":"1","contributes":{"channels":[{"id":"personal","name":"Larkx","driver":"personal-stdio-v1","command":"bridge"}]}}`
	write("lever-plugin.json", []byte(manifest), 0600)
	bridgeScript := `#!/bin/sh
set -eu
printf '{"event":"online","account":"100","region":"feishu"}\n'
if test -f inbox; then
  sed "s/\"created\":0/\"created\":$(date +%s)/" inbox
fi
media="$LEVER_CHANNEL_HOME/media"
printf '%s\n' "$media" > media-dir
while IFS= read -r input; do
  printf '%s\n' "$input" >> calls
  id=$(printf '%s\n' "$input" | sed 's/.*"id":"\([^"]*\)".*/\1/')
  case "$input" in
    *'"method":"context"'*'"message":"401"'*)
      mkdir -p "$media"
      cp sample.png "$media/a.png"
      cp sample.jpg "$media/b.jpg"
      printf '{"id":"%s","status":"ok","text":"","attachments":[{"path":"a.png","name":"image-1.png"},{"path":"b.jpg","name":"image-2.jpg"}]}\n' "$id"
      ;;
    *'"method":"context"'*'"message":"402"'*)
      mkdir -p "$media"
      cp sample.png "$media/good.png"
      printf '<html>not an image</html>' > "$media/bad.html"
      ln -sf "` + outside + `" "$media/link.png"
      cp sample.png "$media/huge.png"
      dd if=/dev/zero bs=1048576 count=5 >> "$media/huge.png" 2>/dev/null
      printf '{"id":"%s","status":"ok","text":"context with bad files","attachments":[{"path":"good.png","name":"image-1.png"},{"path":"bad.html","name":"bad.png"},{"path":"../outside.png","name":"escape.png"},{"path":"link.png","name":"sym.png"},{"path":"huge.png","name":"huge.png"}]}\n' "$id"
      ;;
    *'"method":"context"'*'"message":"403"'*)
      mkdir -p "$media"
      if printf '%s\n' "$input" | grep -q '"includeThreadMedia":true'; then
        cp sample.png "$media/topic.png"
        printf '{"id":"%s","status":"ok","text":"topic root","attachments":[{"path":"topic.png","name":"topic-image-1.png"}]}\n' "$id"
      else
        printf '{"id":"%s","status":"ok","text":"topic root"}\n' "$id"
      fi
      ;;
    *'"method":"context"'*'"message":"404"'*)
      mkdir -p "$media"
      if printf '%s\n' "$input" | grep -q '"includeThreadMedia":true'; then
        cp sample.png "$media/topic2.png"
        printf '{"id":"%s","status":"ok","text":"topic root","attachments":[{"path":"topic2.png","name":"topic-image-1.png"}]}\n' "$id"
      else
        printf '{"id":"%s","status":"ok","text":"topic root"}\n' "$id"
      fi
      ;;
    *)
      printf '{"id":"%s","status":"ok","remoteId":"999"}\n' "$id"
      ;;
  esac
done
`
	write("bridge", []byte(bridgeScript), 0700)

	var installed model.Plugin
	f.request("POST", "/plugins", map[string]string{"directory": dir}, 200, &installed)
	path := "/plugins/" + installed.ID + "/channel"
	var view model.PersonalChannelView
	f.request("GET", path, nil, 200, &view)
	settings := view.Settings
	settings.ContextLimit = 0
	settings.Routes = []model.PersonalChannelRoute{{AgentID: agent.ID, Commands: []string{"/ai"}, Enabled: true}}
	f.request("PUT", path, settings, 200, nil)

	event := func(id, text, kind, thread string, hasImages bool) string {
		msg := map[string]any{
			"id": id, "sender": "100", "chat": "300", "chatName": "研发群",
			"text": text, "kind": kind, "thread": thread, "parent": "", "created": 0,
		}
		if hasImages {
			msg["hasImages"] = true
		}
		data, err := json.Marshal(map[string]any{"event": "message", "message": msg})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	write("inbox", []byte(strings.Join([]string{
		event("401", "/ai [wire] [图片] 看两张图", "dm", "", true),
		event("402", "/ai [wire] [图片] 过滤非法附件", "dm", "", true),
		event("403", "/ai [wire] 话题首次提问", "group", "900", false),
		event("404", "/ai [wire] 话题继续追问", "group", "900", false),
	}, "\n")+"\n"), 0600)
	f.request("POST", path+"/login", map[string]string{"region": "feishu"}, 200, nil)

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		var count int
		if err := f.a.Store.DB.QueryRow("SELECT count(*) FROM channel_deliveries WHERE part='answer' AND status='sent'").Scan(&count); err == nil && count == 4 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	runByMessage := func(message string) model.Run {
		t.Helper()
		var id string
		if err := f.a.Store.DB.QueryRow("SELECT run_id FROM channel_deliveries WHERE part='answer' AND message_id=?", message).Scan(&id); err != nil {
			t.Fatal(message, err)
		}
		return f.wait(id, "completed")
	}
	wireImages := func(run model.Run) int {
		t.Helper()
		for _, item := range run.Items {
			if wire, ok := strings.CutPrefix(item.Text, "wire:"); ok {
				var receipt struct{ Images int }
				if err := json.Unmarshal([]byte(wire), &receipt); err != nil {
					t.Fatal(err)
				}
				return receipt.Images
			}
		}
		t.Fatalf("missing wire receipt in run %s: %+v", run.ID, run.Items)
		return 0
	}

	r401 := runByMessage("401")
	if len(r401.Attachments) != 2 || r401.Attachments[0].Name != "image-1.png" || r401.Attachments[0].MediaType != "image/png" ||
		r401.Attachments[1].Name != "image-2.jpg" || r401.Attachments[1].MediaType != "image/jpeg" {
		t.Fatalf("unexpected attachments on 401: %+v", r401.Attachments)
	}
	if wireImages(r401) != 2 {
		t.Fatalf("expected runtime to receive 2 images for 401, got %d", wireImages(r401))
	}
	for _, att := range r401.Attachments {
		f.request("GET", "/attachments/"+att.ID, nil, 200, nil)
		f.request("DELETE", "/attachments/"+att.ID, map[string]bool{}, 409, nil)
	}

	r402 := runByMessage("402")
	if len(r402.Attachments) != 1 || r402.Attachments[0].Name != "image-1.png" || wireImages(r402) != 1 {
		t.Fatalf("expected only the single valid PNG on 402, got attachments=%+v wireImages=%d", r402.Attachments, wireImages(r402))
	}

	r403 := runByMessage("403")
	if len(r403.Attachments) != 1 || r403.Attachments[0].Name != "topic-image-1.png" || wireImages(r403) != 1 {
		t.Fatalf("expected topic root image on first thread turn 403, got attachments=%+v wireImages=%d", r403.Attachments, wireImages(r403))
	}
	r404 := runByMessage("404")
	if len(r404.Attachments) != 0 || wireImages(r404) != 0 {
		t.Fatalf("expected no repeated topic root image on follow-up turn 404, got attachments=%+v wireImages=%d", r404.Attachments, wireImages(r404))
	}

	// Staging files inside $LEVER_CHANNEL_HOME/media must be cleaned up after ingestion.
	mediaDirRaw, err := os.ReadFile(filepath.Join(dir, "media-dir"))
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(strings.TrimSpace(string(mediaDirRaw)))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected staging media directory to be empty after import, found %d entries", len(entries))
	}
}

func TestPersonalChannelPerRouteReplyOverrides(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX stdio fixture")
	}
	strPtr := func(s string) *string { return &s }
	intPtr := func(n int) *int { return &n }

	f := newFixture(t)
	agent := f.agent("codex")
	dir := t.TempDir()
	write := func(name, contents string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), mode); err != nil {
			t.Fatal(err)
		}
	}
	manifest := `{"manifestVersion":1,"id":"example.personal-overrides","name":"Larkx","version":"1","contributes":{"channels":[{"id":"personal","name":"Larkx","driver":"personal-stdio-v1","command":"bridge"}]}}`
	write("lever-plugin.json", manifest, 0600)
	write("bridge", `#!/bin/sh
set -eu
printf '%s\n' '{"event":"online","account":"100","region":"feishu"}'
sed "s/\"created\":0/\"created\":$(date +%s)/" inbox
while IFS= read -r input; do
  printf '%s\n' "$input" >> calls
  id=$(printf '%s\n' "$input" | sed 's/.*"id":"\([^"]*\)".*/\1/')
  printf '{"id":"%s","status":"ok","text":"ctx","remoteId":"955"}\n' "$id"
done
`, 0700)
	var installed model.Plugin
	f.request("POST", "/plugins", map[string]string{"directory": dir}, 200, &installed)
	path := "/plugins/" + installed.ID + "/channel"
	var view model.PersonalChannelView
	f.request("GET", path, nil, 200, &view)
	if view.Settings.ReplyMode != model.PersonalChannelReplyThread || !view.Settings.ThreadReply {
		t.Fatalf("unexpected default replyMode: %+v", view.Settings)
	}

	// Validation checks for invalid global & per-route reply overrides.
	bad := view.Settings
	bad.Routes = []model.PersonalChannelRoute{{AgentID: agent.ID, Commands: []string{"/bad"}, Enabled: true}}
	bad.ReplyMode = "unknown"
	f.request("PUT", path, bad, 400, nil)
	bad.ReplyMode = model.PersonalChannelReplyThread
	bad.Routes[0].ReplyMode = "invalid"
	f.request("PUT", path, bad, 400, nil)
	bad.Routes[0].ReplyMode = ""
	bad.Routes[0].ChatMode = "invalid"
	f.request("PUT", path, bad, 400, nil)
	bad.Routes[0].ChatMode = ""
	bad.Routes[0].Reaction = strPtr("bad emoji!")
	f.request("PUT", path, bad, 400, nil)
	bad.Routes[0].Reaction = nil
	bad.Routes[0].Signature = strPtr("line1\nline2")
	f.request("PUT", path, bad, 400, nil)
	bad.Routes[0].Signature = nil
	bad.Routes[0].Prompt = strPtr(strings.Repeat("字", 4001))
	f.request("PUT", path, bad, 400, nil)
	bad.Routes[0].Prompt = nil
	bad.Routes[0].ContextLimit = intPtr(51)
	f.request("PUT", path, bad, 400, nil)

	// Configure 4 routes on the same Agent with distinct reply modes and overrides.
	settings := view.Settings
	settings.ReplyMode = model.PersonalChannelReplyThread
	settings.ThreadReply = true
	settings.ChatMode = model.PersonalChannelChatSingle
	settings.Reaction = "THUMBSUP"
	settings.Signature = "GlobalSig"
	settings.Prompt = "Global prompt."
	settings.ContextLimit = 10
	settings.Routes = []model.PersonalChannelRoute{
		{
			AgentID:  agent.ID,
			Commands: []string{"/inherit"},
			Enabled:  true,
		},
		{
			AgentID:      agent.ID,
			Commands:     []string{"/plain"},
			Enabled:      true,
			ReplyMode:    model.PersonalChannelReplyPlain,
			ChatMode:     model.PersonalChannelChatByChat,
			Reaction:     strPtr(""),
			Signature:    strPtr(""),
			Prompt:       strPtr("Plain route prompt."),
			ContextLimit: intPtr(0),
		},
		{
			AgentID:      agent.ID,
			Commands:     []string{"/quote"},
			Enabled:      true,
			ReplyMode:    model.PersonalChannelReplyQuote,
			Reaction:     strPtr("DONE"),
			Signature:    strPtr("Custom · {agent}"),
			Prompt:       strPtr(""),
			ContextLimit: intPtr(5),
		},
		{
			AgentID:      agent.ID,
			Commands:     []string{"/draft"},
			Enabled:      true,
			ReplyMode:    model.PersonalChannelReplyLever,
			Reaction:     strPtr("THINKING"),
			Prompt:       strPtr("Draft only."),
			ContextLimit: intPtr(3),
		},
	}
	f.request("PUT", path, settings, 200, nil)
	f.request("GET", path, nil, 200, &view)
	if len(view.Settings.Routes) != 4 ||
		view.Settings.Routes[1].ReplyMode != model.PersonalChannelReplyPlain ||
		view.Settings.Routes[1].ChatMode != model.PersonalChannelChatByChat ||
		view.Settings.Routes[1].Reaction == nil || *view.Settings.Routes[1].Reaction != "" ||
		view.Settings.Routes[1].Signature == nil || *view.Settings.Routes[1].Signature != "" ||
		view.Settings.Routes[1].ContextLimit == nil || *view.Settings.Routes[1].ContextLimit != 0 ||
		view.Settings.Routes[2].Prompt == nil || *view.Settings.Routes[2].Prompt != "" ||
		view.Settings.Routes[3].ReplyMode != model.PersonalChannelReplyLever {
		t.Fatalf("persisted route overrides mismatch: %+v", view.Settings.Routes)
	}

	event := func(id, chat, text, kind, thread string) string {
		data, err := json.Marshal(map[string]any{"event": "message", "message": map[string]any{
			"id": id, "sender": "100", "chat": chat, "chatName": "研发群",
			"text": text, "kind": kind, "thread": thread, "parent": "", "created": 0,
		}})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	write("inbox", strings.Join([]string{
		event("501", "700", "/inherit [wire] first", "group", ""),
		event("502", "700", "/plain [wire] second", "group", ""),
		event("503", "700", "/plain [wire] in-thread", "group", "888"),
		event("504", "700", "/quote [wire] fourth", "group", ""),
		event("505", "700", "/draft [wire] fifth", "group", ""),
	}, "\n")+"\n", 0600)
	f.request("POST", path+"/login", map[string]string{"region": "feishu"}, 200, nil)

	waitUntil := func(description string, condition func() bool) {
		t.Helper()
		end := time.Now().Add(15 * time.Second)
		for time.Now().Before(end) {
			if condition() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal(description)
	}
	// All 5 runs complete, and exactly 4 (all except /draft lever-only) are delivered.
	waitUntil("all 5 personal runs did not complete", func() bool {
		var completed int
		if err := f.a.Store.DB.QueryRow("SELECT count(*) FROM runs WHERE status='completed'").Scan(&completed); err != nil || completed != 5 {
			return false
		}
		var sent int
		if err := f.a.Store.DB.QueryRow("SELECT count(*) FROM channel_deliveries WHERE part='answer' AND status='sent'").Scan(&sent); err != nil || sent != 4 {
			return false
		}
		var pendingReactions int
		if err := f.a.Store.DB.QueryRow("SELECT count(*) FROM personal_channel_turns WHERE reaction_status='pending'").Scan(&pendingReactions); err != nil || pendingReactions != 0 {
			return false
		}
		return true
	})

	// Parse recorded bridge calls.
	type bridgeCall struct {
		Method   string `json:"method"`
		Message  string `json:"message"`
		Thread   string `json:"thread"`
		Reaction string `json:"reaction"`
		Text     string `json:"text"`
		NoQuote  bool   `json:"noQuote"`
		Limit    int    `json:"limit"`
	}
	rawCalls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	var calls []bridgeCall
	for _, line := range strings.Split(strings.TrimSpace(string(rawCalls)), "\n") {
		if line == "" {
			continue
		}
		var c bridgeCall
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, c)
	}
	findCall := func(method, msg string) (bridgeCall, bool) {
		for _, c := range calls {
			if c.Method == method && c.Message == msg {
				return c, true
			}
		}
		return bridgeCall{}, false
	}

	// 501 (/inherit): thread="501", THUMBSUP, limit=10, noQuote=false, global signature.
	if c, ok := findCall("react", "501"); !ok || c.Reaction != "THUMBSUP" {
		t.Fatalf("expected THUMBSUP reaction on 501, got %+v %v", c, ok)
	}
	if c, ok := findCall("context", "501"); !ok || c.Limit != 10 {
		t.Fatalf("expected context limit 10 on 501, got %+v %v", c, ok)
	}
	if c, ok := findCall("reply", "501"); !ok || c.Thread != "501" || c.NoQuote || !strings.Contains(c.Text, "—— GlobalSig") {
		t.Fatalf("unexpected reply for 501: %+v %v", c, ok)
	}

	// 502 (/plain main group): no react, no context call, thread="", noQuote=true, no signature.
	if c, ok := findCall("react", "502"); ok {
		t.Fatalf("expected no reaction on 502 (overridden off), got %+v", c)
	}
	if c, ok := findCall("context", "502"); ok {
		t.Fatalf("expected no context call on 502 (limit=0, no parent/thread), got %+v", c)
	}
	if c, ok := findCall("reply", "502"); !ok || c.Thread != "" || !c.NoQuote || strings.Contains(c.Text, "—— ") {
		t.Fatalf("unexpected reply for 502: %+v %v", c, ok)
	}

	// 503 (/plain inside existing thread 888): thread="888", noQuote MUST be false!
	if c, ok := findCall("reply", "503"); !ok || c.Thread != "888" || c.NoQuote {
		t.Fatalf("in-thread /plain reply must stay in thread without noQuote: %+v %v", c, ok)
	}

	// 504 (/quote): DONE reaction, limit=5, thread="", noQuote=false, custom signature with {agent}.
	if c, ok := findCall("react", "504"); !ok || c.Reaction != "DONE" {
		t.Fatalf("expected DONE reaction on 504, got %+v %v", c, ok)
	}
	if c, ok := findCall("context", "504"); !ok || c.Limit != 5 {
		t.Fatalf("expected context limit 5 on 504, got %+v %v", c, ok)
	}
	if c, ok := findCall("reply", "504"); !ok || c.Thread != "" || c.NoQuote || !strings.Contains(c.Text, "—— Custom · "+agent.Name) {
		t.Fatalf("unexpected reply for 504: %+v %v", c, ok)
	}

	// 505 (/draft lever-only): THINKING reaction, limit=3, NO reply call at all!
	if c, ok := findCall("react", "505"); !ok || c.Reaction != "THINKING" {
		t.Fatalf("expected THINKING reaction on 505, got %+v %v", c, ok)
	}
	if c, ok := findCall("context", "505"); !ok || c.Limit != 3 {
		t.Fatalf("expected context limit 3 on 505, got %+v %v", c, ok)
	}
	if c, ok := findCall("reply", "505"); ok {
		t.Fatalf("lever-only /draft must never send reply to channel, got %+v", c)
	}

	// Verify all routes unify into Topics on the Agent's single canonical main Chat.
	var overview model.Overview
	f.request("GET", "/overview", nil, 200, &overview)
	if len(overview.Chats) != 1 || overview.Chats[0].Source != "user" {
		t.Fatalf("expected 1 canonical user main Chat for all routes, got %+v", overview.Chats)
	}

	// Inspect wire receipts & channelPrompt per command to verify prompts!
	wireByCommand := map[string]struct {
		prompt    string
		wireInput string
	}{}
	rows, err := f.a.Store.DB.Query("SELECT run_id, command FROM personal_channel_turns")
	if err != nil {
		t.Fatal(err)
	}
	type turnRow struct{ runID, command string }
	var turnRows []turnRow
	for rows.Next() {
		var tr turnRow
		if err := rows.Scan(&tr.runID, &tr.command); err != nil {
			t.Fatal(err)
		}
		turnRows = append(turnRows, tr)
	}
	rows.Close()
	for _, tr := range turnRows {
		run := f.wait(tr.runID, "completed")
		var wireInput string
		for _, item := range run.Items {
			if wire, ok := strings.CutPrefix(item.Text, "wire:"); ok {
				var receipt struct{ Input string }
				if err := json.Unmarshal([]byte(wire), &receipt); err != nil {
					t.Fatal(err)
				}
				wireInput = receipt.Input
			}
		}
		wireByCommand[tr.command+"|"+run.Input] = struct {
			prompt    string
			wireInput string
		}{prompt: run.ChannelPrompt, wireInput: wireInput}
	}
	if got := wireByCommand["/inherit|[wire] first"]; !strings.Contains(got.prompt, "Global prompt.") || !strings.Contains(got.wireInput, "Global prompt.") {
		t.Fatalf("/inherit missing global prompt: %+v", got)
	}
	if got := wireByCommand["/plain|[wire] second"]; !strings.Contains(got.prompt, "Plain route prompt.") || !strings.Contains(got.wireInput, "Plain route prompt.") || strings.Contains(got.prompt, "Global prompt.") {
		t.Fatalf("/plain prompt mismatch: %+v", got)
	}
	if got := wireByCommand["/quote|[wire] fourth"]; strings.Contains(got.prompt, "Global prompt.") || strings.Contains(got.prompt, "\n\n") {
		t.Fatalf("/quote with explicit empty prompt must not inherit global prompt: %+v", got)
	}
	if got := wireByCommand["/draft|[wire] fifth"]; !strings.Contains(got.prompt, "仅在 Lever 内处理，不会自动回复") || !strings.Contains(got.prompt, "Draft only.") || !strings.Contains(got.wireInput, "Draft only.") || strings.Contains(got.prompt, "Global prompt.") {
		t.Fatalf("/draft lever-only prompt mismatch: %+v", got)
	}

	// Verify /draft appears as view.Last with status="local" and no channel_deliveries row.
	var draftDeliveries int
	if err := f.a.Store.DB.QueryRow(`SELECT count(*) FROM channel_deliveries d JOIN personal_channel_turns t ON t.run_id=d.run_id WHERE t.command='/draft'`).Scan(&draftDeliveries); err != nil || draftDeliveries != 0 {
		t.Fatalf("expected 0 channel_deliveries for /draft, got %d (%v)", draftDeliveries, err)
	}
	f.request("GET", path, nil, 200, &view)
	if view.Last == nil || view.Last.Command != "/draft" || view.Last.Status != "local" || view.Last.Reaction != "THINKING" || view.Last.ReactionStatus != "ok" {
		t.Fatalf("expected /draft lever-only turn in view.Last with status=local, got %+v", view.Last)
	}
}
