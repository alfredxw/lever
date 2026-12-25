package httpapi_test

import (
	"encoding/json"
	"strings"
	"testing"

	"lever/internal/app"
	"lever/internal/model"
)

func TestSingleMainlineChannelIsolationPinnedGuardAndSessionWatch(t *testing.T) {
	const appID, secret = "cli_single_mainline_iso", "secret-single-mainline-iso"
	feishu := newFeishuFixture(t, nil)
	f := newFixture(t)
	agent := f.agent("codex")

	// Seed Agent's canonical main Chat with a private main turn and a private local Topic.
	mainChat := f.chat(agent)
	mainRun := f.wait(f.send(mainChat.ID, "main", "", "TOP_SECRET_MAIN_PLAN").ID, "completed")
	privateTopicRun := f.wait(f.send(mainChat.ID, "topic", "", "TOP_SECRET_PRIVATE_TOPIC").ID, "completed")

	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:       appID,
		AppSecret:   secret,
		DisplayName: "隔离验证助手",
		AgentID:     agent.ID,
		Settings: &model.FeishuBotSettings{
			DMMode:       "continuous",
			ReplyStyle:   "text",
			DMAccess:     "admin",
			Admins:       []string{"ou_owner"},
			GroupEnabled: true,
			GroupAccess:  "any",
		},
	}, 200, &view)
	bot := view.Bots[0]
	sock := feishu.nextSocket()
	feishu.waitChannel(f, func(c model.ChannelView) bool {
		return len(c.Bots) == 1 && c.Bots[0].Connection == "online"
	})

	// 1. Target picker must NEVER include kind="main" and pinning to main must be rejected.
	var targets []model.FeishuLeverTarget
	f.request("GET", "/channels/feishu/bots/"+bot.ID+"/targets", nil, 200, &targets)
	foundPrivateTopic := false
	for _, tgt := range targets {
		if tgt.Kind != "topic" || tgt.SessionID == mainRun.SessionID {
			t.Fatalf("target picker must only list topics, never main: %+v", tgt)
		}
		if tgt.SessionID == privateTopicRun.SessionID {
			foundPrivateTopic = true
		}
	}
	if !foundPrivateTopic {
		t.Fatalf("expected private topic %s in targets, got %+v", privateTopicRun.SessionID, targets)
	}

	badPin := bot.Settings
	badPin.ChatOverrides = []model.FeishuChatOverride{{
		ID:              "pin-main-denied",
		ChatID:          "oc_grp_pin_main",
		ChatName:        "禁止绑定主线群",
		SessionMode:     "pinned",
		TargetChatID:    mainChat.ID,
		TargetSessionID: mainRun.SessionID,
	}}
	f.request("PUT", "/channels/feishu/bots/"+bot.ID+"/settings", badPin, 400, nil)

	// 2. External channel DM lands as a Topic on the SAME canonical main Chat,
	//    but is strictly isolated from main and sibling Topics.
	callsPayload, err := json.Marshal([]historyCall{
		{Name: "find_chat_context", Arguments: map[string]any{"query": "TOP_SECRET"}},
		{Name: "read_chat_context", Arguments: map[string]any{"target": mainRun.SessionID}},
		{Name: "read_chat_context", Arguments: map[string]any{"target": privateTopicRun.SessionID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	feishu.event(sock, appID, "iso-dm-1", "oc_iso_dm", "ou_owner", "p2p", "user", "[chat-context] "+string(callsPayload))
	_ = feishu.nextPost()

	var afterDM model.ChannelView
	f.request("GET", "/channels/feishu", nil, 200, &afterDM)
	if len(afterDM.Bots) != 1 || afterDM.Bots[0].ChatID != mainChat.ID || afterDM.Bots[0].DMSessionID == "" {
		t.Fatalf("expected DM to land on canonical main Chat %s with DMSessionID, got %+v", mainChat.ID, afterDM.Bots)
	}
	dmSessionID := afterDM.Bots[0].DMSessionID
	if dmSessionID == mainRun.SessionID || dmSessionID == privateTopicRun.SessionID {
		t.Fatalf("DM Topic collided with existing session: %s", dmSessionID)
	}

	var dmRuns struct {
		Runs []model.Run `json:"runs"`
	}
	f.request("GET", "/sessions/"+dmSessionID+"/runs", nil, 200, &dmRuns)
	if len(dmRuns.Runs) != 1 {
		t.Fatalf("expected 1 run in DM Topic, got %d", len(dmRuns.Runs))
	}
	dmRun := f.wait(dmRuns.Runs[0].ID, "completed")
	var receipt struct {
		Results []historyResult
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(dmRun.Items[0].Text, "context:")), &receipt); err != nil {
		t.Fatalf("unexpected context receipt: %s", dmRun.Items[0].Text)
	}
	if len(receipt.Results) != 3 {
		t.Fatalf("expected 3 tool results, got %+v", receipt.Results)
	}
	for _, m := range receipt.Results[0].Body.Matches {
		if m.SessionID == mainRun.SessionID || m.SessionID == privateTopicRun.SessionID || strings.Contains(m.Text, "TOP_SECRET") {
			t.Fatalf("external channel Topic leaked private Chat/Topic via find_chat_context: %+v", m)
		}
	}
	if receipt.Results[1].Error == "" || len(receipt.Results[1].Body.Messages) != 0 {
		t.Fatalf("external channel Topic was allowed to read main session: %+v", receipt.Results[1])
	}
	if receipt.Results[2].Error == "" || len(receipt.Results[2].Body.Messages) != 0 {
		t.Fatalf("external channel Topic was allowed to read sibling private Topic: %+v", receipt.Results[2])
	}

	// 3. Desktop cannot reply directly to the read-only Bot DM Topic (409),
	//    can still message main freely, and can Fork the Bot Topic into a writable local Topic.
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(), ChatID: mainChat.ID, SessionID: dmSessionID, Operation: "reply", Text: "blocked desktop reply",
	}, 409, nil)

	var forked model.SessionView
	f.request("POST", "/sessions/"+dmSessionID+"/fork", model.ForkSessionInput{}, 200, &forked)
	if forked.Session.ID == "" || forked.Session.ID == dmSessionID || forked.Session.ChatID != mainChat.ID || forked.Session.Channel != nil {
		t.Fatalf("unexpected forked Topic session: %+v", forked)
	}
	forkedRun := f.wait(f.send(mainChat.ID, "reply", forked.Session.ID, "writable local follow-up").ID, "completed")
	if forkedRun.SessionID != forked.Session.ID {
		t.Fatalf("unexpected forked run session: %+v", forkedRun)
	}

	// 4. Session Watch with DeliverToChannel=true works on the channel Topic even though canonical Chat.Channel == "".
	var watch model.Automation
	f.request("POST", "/tasks/automations", model.AutomationInput{
		Name:   "Channel topic watch",
		Prompt: "Check build status",
		Trigger: model.AutomationTrigger{
			Kind: "schedule",
			Schedule: &model.AutomationSchedule{
				IntervalMinutes: 30,
			},
		},
		Destination: model.AutomationDestination{
			Mode:      "session",
			AgentID:   agent.ID,
			ChatID:    mainChat.ID,
			SessionID: dmSessionID,
		},
		SessionBound:     true,
		DeliverToChannel: true,
	}, 200, &watch)
	if !watch.DeliverToChannel || watch.Destination.SessionID != dmSessionID {
		t.Fatalf("expected channel session watch with DeliverToChannel=true, got %+v", watch)
	}
}

func TestAgentTargetedSendAndComparisonConvergeOntoCanonicalMainChat(t *testing.T) {
	f := newFixture(t)
	agentA := f.agent("codex")
	agentB := f.agent("claude")

	// 1. First topic send by AgentID creates the canonical main Chat atomically.
	var topic1 model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(),
		AgentID:   agentA.ID,
		Operation: "topic",
		Text:      "First forwarded topic",
	}, 200, &topic1)
	f.wait(topic1.ID, "completed")

	// 2. Subsequent main send by AgentID reuses that same canonical main Chat (creates its main session).
	var main1 model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(),
		AgentID:   agentA.ID,
		Operation: "main",
		Delivery:  "queue",
		Text:      "First main turn via agentId",
	}, 200, &main1)
	f.wait(main1.ID, "completed")
	if main1.ChatID != topic1.ChatID {
		t.Fatalf("expected agentId main send to reuse canonical Chat %s, got %s", topic1.ChatID, main1.ChatID)
	}

	// 3. Second topic send by AgentID reuses the canonical main Chat with a new topic session.
	var topic2 model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(),
		AgentID:   agentA.ID,
		Operation: "topic",
		Text:      "Second forwarded topic",
	}, 200, &topic2)
	f.wait(topic2.ID, "completed")
	if topic2.ChatID != topic1.ChatID || topic2.SessionID == topic1.SessionID {
		t.Fatalf("expected second topic in canonical Chat %s with new session, got %+v", topic1.ChatID, topic2)
	}

	// 4. Comparison initiated by AgentID also reuses canonical main Chat for the initiating Agent.
	var comp model.Comparison
	f.request("POST", "/comparisons", model.ComparisonInput{
		CommandID: app.ID(),
		AgentID:   agentA.ID,
		AgentIDs:  []string{agentA.ID, agentB.ID},
		Text:      "Compare on canonical chat",
	}, 200, &comp)
	if comp.ChatID != topic1.ChatID {
		t.Fatalf("expected comparison to reuse canonical Chat %s, got %s", topic1.ChatID, comp.ChatID)
	}

	var overview model.Overview
	f.request("GET", "/overview", nil, 200, &overview)
	agentAChats := 0
	for _, c := range overview.Chats {
		if c.AgentID == agentA.ID {
			agentAChats++
		}
	}
	if agentAChats != 1 {
		t.Fatalf("expected exactly 1 canonical Chat for agentA, got %d", agentAChats)
	}
}
