package httpapi_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/cli"
	"lever/internal/model"
)

func TestMainAgentRoutingAndSteer(t *testing.T) {
	for _, kind := range []string{"codex", "claude", "pi", "acp", "antigravity", "dsh"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			var agent model.Agent
			trigger := "[steer-open]"
			switch kind {
			case "acp":
				agent = f.acpAgent(f.acpProvider("with-extension", "--steering-extension"))
			case "antigravity":
				agent = f.acpAgent(model.Provider{ID: kind, Name: kind})
			case "codex", "claude":
				agent = f.agent(kind)
				trigger = "[hang]"
			default:
				agent = f.piAgent()
				agent.Profile.Provider = kind
			}
			agent.Name = "Lever"
			f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
			chat := f.chat(agent)
			first := f.wait(f.send(chat.ID, "main", "", "quick question").ID, "completed")
			if !strings.Contains(app.RunOutputText(first), "lever topic create --run") || strings.Contains(app.RunOutputText(first), "delegate_start") {
				t.Fatalf("unexpected main chat instructions: %s", app.RunOutputText(first))
			}
			worker := f.wait(f.send(chat.ID, "topic", "", "execute here").ID, "completed")
			if strings.Contains(app.RunOutputText(worker), "lever topic create --run") {
				t.Fatal("main chat prompt leaked into a Topic")
			}
			if kind == "dsh" {
				return
			}
			agent.Profile.DelegationPolicy = model.DelegationPolicyAll
			f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
			active := f.send(chat.ID, "main", "", trigger)
			for deadline := time.Now().Add(6 * time.Second); !active.CanSteer; time.Sleep(10 * time.Millisecond) {
				f.request("GET", "/runs/"+active.ID, nil, 200, &active)
				if time.Now().After(deadline) {
					t.Fatalf("main chat not steerable: %s", active.Status)
				}
			}
			const update = "Keep the original task and also investigate two unrelated issues"
			var steer model.Run
			f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Delivery: "steer", SteerRunID: active.ID, Text: update}, 200, &steer)
			done := f.wait(active.ID, "completed")
			for _, want := range []string{"unrelated to ongoing work", "lever topic create --run", "lever topic reply", "delegate_start", "delegate_reply", update} {
				if !strings.Contains(app.RunOutputText(done), want) {
					t.Fatalf("steer missing %q: %s", want, app.RunOutputText(done))
				}
			}
			if got := f.wait(steer.ID, "steered"); got.Input != update || got.Error != "" {
				t.Fatal(got)
			}
		})
	}
}

func TestMainAgentTopicWorkAndReceipts(t *testing.T) {
	f := newFixture(t)
	f.startLocalCLI()
	agent := f.agent("pi")
	agent.Avatar = &model.Avatar{Kind: "preset", Value: model.StarterAvatarPreset}
	f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
	chat := f.chat(agent)
	parent := f.wait(f.send(chat.ID, "main", "", "[pi-question]").ID, "waiting_user")
	token, err := os.ReadFile(filepath.Join(f.root, "pi-execution-token"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LEVER_AGENT_URL", f.s.URL+"/agent-cli")
	t.Setenv("LEVER_EXECUTION_TOKEN", strings.TrimSpace(string(token)))
	const tasks = `[{"title":"Task A","brief":"[pi-question]","requestKey":"a","autoRun":true},{"title":"Task B","brief":"inspect B","requestKey":"b","autoRun":true},{"title":"Proposal","requestKey":"draft"}]`
	call := func(out any, args ...string) error {
		t.Helper()
		var stdout, stderr bytes.Buffer
		_, err := cli.RunWithInput(args, f.a.Store.Dir, strings.NewReader(""), &stdout, &stderr)
		if err == nil && out != nil {
			if err := json.Unmarshal(stdout.Bytes(), out); err != nil {
				t.Fatalf("invalid result: %v %s", err, stdout.String())
			}
		}
		return err
	}
	var topics []app.TopicCreateResult
	for i := 0; i < 2; i++ {
		if err := call(&topics, "topic", "create", "--json", tasks); err != nil {
			t.Fatal(err)
		}
		if len(topics) != 3 || !topics[0].AutoStarted || !topics[1].AutoStarted || topics[2].AutoStarted || topics[0].Created != (i == 0) {
			t.Fatalf("unexpected dispatch: %+v", topics)
		}
	}
	var links model.ChatDelegations
	f.request("GET", "/chats/"+chat.ID+"/delegations", nil, 200, &links)
	if len(links.Outgoing[parent.ID]) != 2 {
		t.Fatalf("expected two independent tasks: %+v", links)
	}
	var taskA string
	for _, child := range links.Outgoing[parent.ID] {
		if !child.Topic || child.ChatID != chat.ID || child.AgentID != agent.ID {
			t.Fatal(child)
		}
		if child.SessionID == topics[0].SessionID {
			taskA = child.RunID
			f.wait(child.RunID, "waiting_user")
		} else {
			done := f.wait(child.RunID, "completed")
			if !strings.Contains(app.RunOutputText(done), "Execute this background Topic") || strings.Contains(app.RunOutputText(done), "lever topic create --run") {
				t.Fatal(done.Items)
			}
		}
	}
	reply := func(id, text string, out any) error {
		return call(out, "topic", "reply", "--session", id, "--request-key", "follow", "--text", text)
	}
	if err := reply(topics[2].SessionID, "do not start this", nil); err == nil {
		t.Fatal("accepted a reply to a draft")
	}
	var follow, replay model.Delegation
	if err := reply(topics[0].SessionID, "include regression tests", &follow); err != nil {
		t.Fatal(err)
	}
	if err := reply(topics[0].SessionID, "include regression tests", &replay); err != nil || follow.RunID != replay.RunID || follow.Turn != 2 {
		t.Fatal(follow, replay, err)
	}
	if err := reply(topics[0].SessionID, "conflicting edit", nil); err == nil {
		t.Fatal("reused request key for different work")
	}
	f.wait(follow.RunID, "queued")
	f.continueMainAgentQuestion(taskA)
	f.wait(follow.RunID, "completed")
	loadConv := func(sessionID string) model.Conversation {
		t.Helper()
		var ov model.Overview
		f.request("GET", "/overview", nil, 200, &ov)
		for _, c := range ov.Conversations {
			if c.ID == sessionID {
				return c
			}
		}
		t.Fatalf("missing conversation %s in overview", sessionID)
		return model.Conversation{}
	}
	// Before Master's receipt turn completes, finished background topics remain unread.
	for _, topicID := range []string{topics[0].SessionID, topics[1].SessionID} {
		if c := loadConv(topicID); c.UnreadSequence == 0 || c.ReadSequence >= c.UnreadSequence {
			t.Fatalf("expected background topic %s unread before receipt completes: %+v", topicID, c)
		}
	}
	var page model.ChatView
	f.request("GET", "/chats/"+chat.ID, nil, 200, &page)
	for _, r := range page.Runs {
		if len(r.DelegationReceipts) > 0 {
			t.Fatal("receipt interrupted the busy parent")
		}
	}
	f.continueMainAgentQuestion(parent.ID)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		f.request("GET", "/chats/"+chat.ID, nil, 200, &page)
		for _, r := range page.Runs {
			if len(r.DelegationReceipts) == 0 {
				continue
			}
			if len(r.DelegationReceipts) != 3 || r.SessionID != parent.SessionID || !strings.Contains(r.Input, "Background Topic: Task A") {
				t.Fatalf("unexpected wake: %+v", r)
			}
			f.wait(r.ID, "completed")
			// Once Master's receipt turn completes, receipted background topics clear
			// their unread dots while Master's own main chat remains unread.
			for _, topicID := range []string{topics[0].SessionID, topics[1].SessionID} {
				if c := loadConv(topicID); c.UnreadSequence == 0 || c.ReadSequence != c.UnreadSequence || c.ReadAt <= 0 {
					t.Fatalf("expected background topic %s acknowledged after receipt completes: %+v", topicID, c)
				}
			}
			if mainConv := loadConv(parent.SessionID); mainConv.UnreadSequence == 0 || mainConv.ReadSequence >= mainConv.UnreadSequence {
				t.Fatalf("expected Master main chat to stay unread after receipt reply: %+v", mainConv)
			}
			f.request("GET", "/chats/"+chat.ID+"/delegations", nil, 200, &links)
			for _, child := range links.Outgoing[parent.ID] {
				if child.ReceiptCompletedAt == "" {
					t.Fatalf("expected receiptCompletedAt after Master receipt completed: %+v", child)
				}
			}
			// A subsequent direct user turn in that topic must become unread again.
			manual := f.wait(f.send(chat.ID, "reply", topics[1].SessionID, "manual follow-up").ID, "completed")
			if c := loadConv(topics[1].SessionID); c.UnreadSequence != manual.UnreadSequence || c.ReadSequence >= c.UnreadSequence {
				t.Fatalf("expected later direct turn in topic to become unread again: %+v (manual=%d)", c, manual.UnreadSequence)
			}
			return
		}
	}
	t.Fatal("missing automatic topic receipts")
}

func (f *fixture) continueMainAgentQuestion(runID string) {
	t := f.t
	t.Helper()
	var overview model.Overview
	f.request("GET", "/overview", nil, 200, &overview)
	for _, req := range overview.Requests {
		if req.RunID == runID && req.Status == "pending" {
			f.request("POST", "/requests/"+req.ID+"/answer", model.Answer{Allow: true, Answers: map[string][]string{"value": {"continue"}}}, 200, nil)
			f.wait(runID, "completed")
			return
		}
	}
	t.Fatalf("missing question for %s", runID)
}

func TestMainAgentRemainsAvailableWithActiveTopic(t *testing.T) {
	f := newFixture(t)
	agent := f.piAgent()
	agent.Name = "Lever"
	f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
	chat := f.chat(agent)
	token := func() string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(f.root, "pi-execution-token"))
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + strings.TrimSpace(string(raw))
	}
	parent := f.wait(f.send(chat.ID, "main", "", "[pi-question]").ID, "waiting_user")
	items := []app.TopicCreateItem{{Title: "Ongoing audit", Brief: "[pi-question]", AutoRun: true, RequestKey: "audit"}}
	parentToken := token()
	topics, err := f.a.CreateTopicsCLI(t.Context(), parentToken, items)
	if err != nil || len(topics) != 1 || !topics[0].AutoStarted {
		t.Fatal(topics, err)
	}
	var view model.SessionView
	f.request("GET", "/sessions/"+topics[0].SessionID, nil, 200, &view)
	if view.Root == nil {
		t.Fatal("missing auto-run")
	}
	child := f.wait(view.Root.ID, "waiting_user")
	if _, err := f.a.CreateTopicsCLI(t.Context(), token(), items); err == nil {
		t.Fatal("worker recursively dispatched another Topic")
	}
	// Stopping a second assignment with a queued update must leave the
	// original audit and main chat intact.
	stoppable, err := f.a.CreateTopicsCLI(t.Context(), parentToken, []app.TopicCreateItem{
		{Title: "Second task", Brief: "[pi-question]", RequestKey: "other", AutoRun: true},
	})
	if err != nil || len(stoppable) != 1 || !stoppable[0].AutoStarted {
		t.Fatal(stoppable, err)
	}
	queued, err := f.a.ReplyTopicCLI(t.Context(), parentToken, app.TopicReplyInput{SessionID: stoppable[0].SessionID, RequestKey: "update", Text: "additional requirement"})
	if err != nil || len(queued.RunIDs) != 2 {
		t.Fatal(queued, err)
	}
	f.wait(queued.RunIDs[0], "waiting_user")
	f.wait(queued.RunIDs[1], "queued")
	f.request("POST", "/delegations/"+queued.ID+"/stop", nil, 200, nil)
	f.wait(queued.RunIDs[0], "interrupted")
	f.wait(queued.RunIDs[1], "cancelled")
	f.wait(child.ID, "waiting_user")
	f.continueMainAgentQuestion(parent.ID)
	next := f.wait(f.send(chat.ID, "main", "", "unrelated quick question").ID, "completed")
	if text := app.RunOutputText(next); !strings.Contains(text, topics[0].SessionID) || !strings.Contains(text, "Ongoing audit") || strings.Contains(text, "delegate_list") {
		t.Fatalf("missing owned topic or advertised disabled delegation tools: %s", text)
	}
	other := f.wait(f.send(f.chat(agent).ID, "main", "", "[pi-question]").ID, "waiting_user")
	if _, err := f.a.ReplyTopicCLI(t.Context(), token(), app.TopicReplyInput{SessionID: topics[0].SessionID, RequestKey: "wrong-chat", Text: "wrong chat"}); err == nil {
		t.Fatal("another chat could update this Topic")
	}
	f.continueMainAgentQuestion(other.ID)
	f.continueMainAgentQuestion(child.ID)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var wake string
		if err := f.a.Store.DB.QueryRow("SELECT wake_run_id FROM delegation_runs WHERE child_run_id=?", child.ID).Scan(&wake); err != nil {
			t.Fatal(err)
		}
		if wake != "" {
			got := f.wait(wake, "completed")
			if got.SessionID != parent.SessionID || len(got.DelegationReceipts) != 1 || got.DelegationReceipts[0].RunID != child.ID {
				t.Fatal(got)
			}
			return
		}
	}
	t.Fatal("child completion failed to wake idle main chat")
}

func TestIndependentAgentMainChatCoordinationAndReceipts(t *testing.T) {
	f := newFixture(t)
	f.startLocalCLI()
	// Create an ordinary independent project Agent (NOT named Lever, no starter preset).
	agent := f.agent("pi")
	agent.Name = "Project Alpha"
	f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
	chat := f.chat(agent)

	// Verify independent Agent's direct main chat gets super-input coordination prompt
	// (including same-repo concurrent guidance), while a standalone Topic does not.
	first := f.wait(f.send(chat.ID, "main", "", "quick question").ID, "completed")
	out := app.RunOutputText(first)
	if !strings.Contains(out, "lever topic create --run") || !strings.Contains(out, "Same-repo concurrent edits are fine") {
		t.Fatalf("independent Agent main chat missing coordination instructions: %s", out)
	}
	manualTopic := f.wait(f.send(chat.ID, "topic", "", "manual isolated topic").ID, "completed")
	if strings.Contains(app.RunOutputText(manualTopic), "lever topic create --run") {
		t.Fatal("main chat prompt leaked into manual Topic on independent Agent")
	}

	// Dispatch background Topic from independent Agent's main chat and verify automatic receipt + reply CLI.
	parent := f.wait(f.send(chat.ID, "main", "", "[pi-question]").ID, "waiting_user")
	token, err := os.ReadFile(filepath.Join(f.root, "pi-execution-token"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LEVER_AGENT_URL", f.s.URL+"/agent-cli")
	t.Setenv("LEVER_EXECUTION_TOKEN", strings.TrimSpace(string(token)))
	call := func(out any, args ...string) error {
		t.Helper()
		var stdout, stderr bytes.Buffer
		_, err := cli.RunWithInput(args, f.a.Store.Dir, strings.NewReader(""), &stdout, &stderr)
		if err == nil && out != nil {
			if err := json.Unmarshal(stdout.Bytes(), out); err != nil {
				t.Fatalf("invalid result: %v %s", err, stdout.String())
			}
		}
		return err
	}
	var created app.TopicCreateResult
	if err := call(&created, "topic", "create", "--run", "--title", "Create commits", "--request-key", "commits", "--brief", "[pi-question]"); err != nil {
		t.Fatal(err)
	}
	if !created.AutoStarted || created.SessionID == "" {
		t.Fatalf("expected auto-started background Topic on independent Agent: %+v", created)
	}
	var follow model.Delegation
	if err := call(&follow, "topic", "reply", "--session", created.SessionID, "--request-key", "amend", "--text", "group by package"); err != nil {
		t.Fatalf("independent Agent topic reply failed: %v", err)
	}
	if follow.Turn != 2 {
		t.Fatalf("unexpected follow-up turn: %+v", follow)
	}
	var links model.ChatDelegations
	f.request("GET", "/chats/"+chat.ID+"/delegations", nil, 200, &links)
	if len(links.Outgoing[parent.ID]) != 2 {
		t.Fatalf("expected 2 background topic runs (turn 1 + follow-up) on independent Agent: %+v", links)
	}
	f.wait(links.Outgoing[parent.ID][0].RunID, "waiting_user")
	f.wait(follow.RunID, "queued")
	f.continueMainAgentQuestion(links.Outgoing[parent.ID][0].RunID)
	f.wait(follow.RunID, "completed")
	f.continueMainAgentQuestion(parent.ID)

	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var page model.ChatView
		f.request("GET", "/chats/"+chat.ID, nil, 200, &page)
		for _, r := range page.Runs {
			if len(r.DelegationReceipts) > 0 && r.SessionID == parent.SessionID {
				f.wait(r.ID, "completed")
				return
			}
		}
	}
	t.Fatal("independent Agent main chat did not receive automatic background Topic receipt")
}

func TestBidirectionalTopicAndMainReceiptReadSync(t *testing.T) {
	f := newFixture(t)
	f.startLocalCLI()
	agent := f.agent("pi")
	agent.Name = "Bidirectional"
	f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
	chat := f.chat(agent)

	loadConv := func(sessionID string) model.Conversation {
		t.Helper()
		var ov model.Overview
		f.request("GET", "/overview", nil, 200, &ov)
		for _, c := range ov.Conversations {
			if c.ID == sessionID {
				return c
			}
		}
		t.Fatalf("missing conversation %s in overview", sessionID)
		return model.Conversation{}
	}
	isUnread := func(c model.Conversation) bool {
		return c.UnreadSequence > 0 && c.ReadSequence < c.UnreadSequence
	}
	markRead := func(sessionID string, seq int64) {
		t.Helper()
		f.request("POST", "/sessions/read", map[string]any{
			"items": []model.ReadMark{{SessionID: sessionID, Sequence: seq}},
		}, 200, nil)
	}
	callCLI := func(token string, out any, args ...string) {
		t.Helper()
		t.Setenv("LEVER_AGENT_URL", f.s.URL+"/agent-cli")
		t.Setenv("LEVER_EXECUTION_TOKEN", token)
		var stdout, stderr bytes.Buffer
		if _, err := cli.RunWithInput(args, f.a.Store.Dir, strings.NewReader(""), &stdout, &stderr); err != nil {
			t.Fatalf("cli %v failed: %v stderr=%s", args, err, stderr.String())
		}
		if out != nil {
			if err := json.Unmarshal(stdout.Bytes(), out); err != nil {
				t.Fatalf("unmarshal %s: %v", stdout.String(), err)
			}
		}
	}
	waitForWakeRun := func(exclude map[string]bool) model.Run {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			var page model.ChatView
			f.request("GET", "/chats/"+chat.ID, nil, 200, &page)
			for _, r := range page.Runs {
				if len(r.DelegationReceipts) > 0 && !exclude[r.ID] {
					return f.wait(r.ID, "completed")
				}
			}
		}
		t.Fatal("timed out waiting for main chat receipt wake run")
		return model.Run{}
	}

	// Case 1: Main chat receipt finishes first (auto-reading topics), then user opens
	// both topics one by one -> partial read keeps main unread, full read clears main.
	parent1 := f.wait(f.send(chat.ID, "main", "", "[pi-question]").ID, "waiting_user")
	rawTok, err := os.ReadFile(filepath.Join(f.root, "pi-execution-token"))
	if err != nil {
		t.Fatal(err)
	}
	tok1 := strings.TrimSpace(string(rawTok))
	var topics1 []app.TopicCreateResult
	callCLI(tok1, &topics1, "topic", "create", "--json", `[{"title":"Topic One","brief":"work 1","requestKey":"t1","autoRun":true},{"title":"Topic Two","brief":"work 2","requestKey":"t2","autoRun":true}]`)
	var links model.ChatDelegations
	f.request("GET", "/chats/"+chat.ID+"/delegations", nil, 200, &links)
	if len(links.Outgoing[parent1.ID]) != 2 {
		t.Fatalf("expected 2 background topic runs: %+v", links.Outgoing[parent1.ID])
	}
	for _, child := range links.Outgoing[parent1.ID] {
		doneChild := f.wait(child.RunID, "completed")
		if !doneChild.AutoWakeReceipt {
			t.Fatalf("expected background topic run %s to set AutoWakeReceipt=true", doneChild.ID)
		}
	}
	f.continueMainAgentQuestion(parent1.ID)
	// Mark parent1 read so only the receipt wake run is unread on main.
	mainAfterParent1 := loadConv(parent1.SessionID)
	markRead(parent1.SessionID, mainAfterParent1.UnreadSequence)

	wake1 := waitForWakeRun(map[string]bool{})
	if !isUnread(loadConv(parent1.SessionID)) {
		t.Fatalf("expected main chat unread after wake1 %s completed", wake1.ID)
	}
	// Direction 1 already auto-read both topics.
	t1Conv := loadConv(topics1[0].SessionID)
	t2Conv := loadConv(topics1[1].SessionID)
	if isUnread(t1Conv) || isUnread(t2Conv) {
		t.Fatalf("expected both topics auto-read by wake1: t1=%+v t2=%+v", t1Conv, t2Conv)
	}

	// Reading only Topic One must keep main chat wake1 unread (partial receipt).
	markRead(topics1[0].SessionID, t1Conv.UnreadSequence)
	if !isUnread(loadConv(parent1.SessionID)) {
		t.Fatalf("expected main chat still unread after reading only 1 of 2 receipted topics")
	}

	// Reading Topic Two completes all receipts summarized by wake1 -> main chat becomes read!
	markRead(topics1[1].SessionID, t2Conv.UnreadSequence)
	if mainAfterBoth := loadConv(parent1.SessionID); isUnread(mainAfterBoth) {
		t.Fatalf("expected main chat receipt wake1 auto-read after both topics read by user: %+v", mainAfterBoth)
	}

	// Case 2: User reads background topic BEFORE main chat receipt wake completes ->
	// when main chat wake run finishes, it auto-acknowledges itself immediately.
	parent2 := f.wait(f.send(chat.ID, "main", "", "[pi-question]").ID, "waiting_user")
	rawTok, err = os.ReadFile(filepath.Join(f.root, "pi-execution-token"))
	if err != nil {
		t.Fatal(err)
	}
	tok2 := strings.TrimSpace(string(rawTok))
	var topics2 []app.TopicCreateResult
	callCLI(tok2, &topics2, "topic", "create", "--json", `[{"title":"Topic Early","brief":"early work","requestKey":"t3","autoRun":true}]`)
	f.request("GET", "/chats/"+chat.ID+"/delegations", nil, 200, &links)
	if len(links.Outgoing[parent2.ID]) != 1 {
		t.Fatalf("expected 1 background topic run for parent2: %+v", links.Outgoing[parent2.ID])
	}
	f.wait(links.Outgoing[parent2.ID][0].RunID, "completed")
	// User reads Topic Early while parent2 is still waiting (before wake2 runs).
	earlyConv := loadConv(topics2[0].SessionID)
	if !isUnread(earlyConv) {
		t.Fatalf("expected Topic Early unread before user reads it: %+v", earlyConv)
	}
	markRead(topics2[0].SessionID, earlyConv.UnreadSequence)

	f.continueMainAgentQuestion(parent2.ID)
	mainAfterParent2 := loadConv(parent2.SessionID)
	markRead(parent2.SessionID, mainAfterParent2.UnreadSequence)

	wake2 := waitForWakeRun(map[string]bool{wake1.ID: true})
	if mainAfterWake2 := loadConv(parent2.SessionID); isUnread(mainAfterWake2) {
		t.Fatalf("expected wake2 %s to auto-read itself because user already read Topic Early: %+v", wake2.ID, mainAfterWake2)
	}

	// Manual user reply in Topic Early must NOT set AutoWakeReceipt.
	manual := f.wait(f.send(chat.ID, "reply", topics2[0].SessionID, "manual follow-up").ID, "completed")
	if manual.AutoWakeReceipt {
		t.Fatalf("expected manual topic reply to have AutoWakeReceipt=false")
	}
}
