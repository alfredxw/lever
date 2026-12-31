package app

import (
	"strings"
	"testing"

	"lever/internal/model"
)

func TestComposePersonalPrompt(t *testing.T) {
	t.Run("builtin feishu group thread without custom prompt", func(t *testing.T) {
		got := composePersonalPrompt(true, "Larkx", "feishu", "group", true, model.PersonalChannelReplyThread, "/ai", "   ")
		for _, want := range []string{
			"飞书群聊中的 /ai 指令触发",
			"自动以当前用户账号直接发送到该群聊话题",
			"直接输出要发送的正文",
			"不要再调用发消息工具重复发送本轮回复",
			`<at id="数字userId">@显示名</at>`,
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("expected %q in prompt: %q", want, got)
			}
		}
		if strings.Contains(got, "\n\n") {
			t.Fatalf("expected no trailing separator when custom prompt is blank: %q", got)
		}
	})

	t.Run("builtin lark dm with custom prompt", func(t *testing.T) {
		got := composePersonalPrompt(true, "Larkx", "lark", "dm", false, model.PersonalChannelReplyQuote, "/review", "  Keep replies concise.  ")
		if !strings.Contains(got, "Lark私聊中的 /review 指令触发") || !strings.Contains(got, "直接发送到该私聊，") {
			t.Fatalf("unexpected lark dm prompt: %q", got)
		}
		if !strings.HasSuffix(got, "\n\nKeep replies concise.") {
			t.Fatalf("expected trimmed custom prompt appended after blank line: %q", got)
		}
	})

	t.Run("lever only mode clarifies no auto delivery", func(t *testing.T) {
		got := composePersonalPrompt(true, "Larkx", "feishu", "group", false, model.PersonalChannelReplyLever, "/draft", "拟两版语气")
		for _, want := range []string{
			"飞书群聊中的 /draft 指令触发",
			"仅在 Lever 内处理，不会自动回复到原群聊",
			"不要调用发消息工具向原会话发送消息",
			"\n\n拟两版语气",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("expected %q in lever-only prompt: %q", want, got)
			}
		}
		if strings.Contains(got, "自动以当前用户账号直接发送") {
			t.Fatalf("lever-only prompt must not claim auto delivery: %q", got)
		}
	})

	t.Run("third-party personal channel fallback", func(t *testing.T) {
		named := composePersonalPrompt(false, "MyChannel", "feishu", "group", false, model.PersonalChannelReplyPlain, "/ask", "")
		if !strings.Contains(named, "MyChannel群聊中的 /ask 指令触发") || !strings.Contains(named, "直接发送到该群聊，") {
			t.Fatalf("unexpected custom channel prompt: %q", named)
		}
		unnamed := composePersonalPrompt(false, "   ", "feishu", "dm", true, model.PersonalChannelReplyThread, "/ask", "")
		if !strings.Contains(unnamed, "外部渠道私聊中的 /ask 指令触发") || !strings.Contains(unnamed, "直接发送到该私聊话题，") {
			t.Fatalf("unexpected fallback channel prompt: %q", unnamed)
		}
	})
}

func TestPersonalConfigResolveRoute(t *testing.T) {
	strPtr := func(s string) *string { return &s }
	intPtr := func(n int) *int { return &n }

	base := personalConfig{
		PersonalChannelSettings: model.PersonalChannelSettings{
			ChatMode:     model.PersonalChannelChatSingle,
			ReplyMode:    model.PersonalChannelReplyThread,
			ThreadReply:  true,
			Reaction:     "OnIt",
			Signature:    "Global · {agent}",
			Prompt:       "Global prompt.",
			ContextLimit: 20,
		},
	}

	inherited := base.resolveRoute(model.PersonalChannelRoute{
		AgentID:  "a1",
		Commands: []string{"/ai"},
		Enabled:  true,
	})
	if inherited.ReplyMode != model.PersonalChannelReplyThread ||
		inherited.ChatMode != model.PersonalChannelChatSingle ||
		inherited.Reaction != "OnIt" ||
		inherited.Signature != "Global · {agent}" ||
		inherited.Prompt != "Global prompt." ||
		inherited.ContextLimit != 20 {
		t.Fatalf("unexpected inherited route settings: %+v", inherited)
	}

	overridden := base.resolveRoute(model.PersonalChannelRoute{
		AgentID:      "a1",
		Commands:     []string{"/plain"},
		Enabled:      true,
		ReplyMode:    model.PersonalChannelReplyPlain,
		ChatMode:     model.PersonalChannelChatByChat,
		Reaction:     strPtr(""),
		Signature:    strPtr(""),
		Prompt:       strPtr(""),
		ContextLimit: intPtr(0),
	})
	if overridden.ReplyMode != model.PersonalChannelReplyPlain ||
		overridden.ChatMode != model.PersonalChannelChatByChat ||
		overridden.Reaction != "" ||
		overridden.Signature != "" ||
		overridden.Prompt != "" ||
		overridden.ContextLimit != 0 {
		t.Fatalf("explicit empty/zero overrides must override global defaults: %+v", overridden)
	}

	custom := base.resolveRoute(model.PersonalChannelRoute{
		AgentID:      "a1",
		Commands:     []string{"/draft"},
		Enabled:      true,
		ReplyMode:    model.PersonalChannelReplyLever,
		Reaction:     strPtr("THINKING"),
		Signature:    strPtr("Custom"),
		Prompt:       strPtr("Route prompt."),
		ContextLimit: intPtr(5),
	})
	if custom.ReplyMode != model.PersonalChannelReplyLever ||
		custom.ChatMode != model.PersonalChannelChatSingle ||
		custom.Reaction != "THINKING" ||
		custom.Signature != "Custom" ||
		custom.Prompt != "Route prompt." ||
		custom.ContextLimit != 5 {
		t.Fatalf("unexpected custom route overrides: %+v", custom)
	}

	legacy := personalConfig{
		PersonalChannelSettings: model.PersonalChannelSettings{
			ThreadReply: false,
		},
	}
	if got := legacy.effectiveReplyMode(); got != model.PersonalChannelReplyQuote {
		t.Fatalf("legacy ThreadReply=false should resolve to quote, got %q", got)
	}
}

func TestChannelReplyRetainsFinalPhaseRepliesAcrossTools(t *testing.T) {
	got := channelReply(channelDelivery{
		part: "answer",
		run: model.Run{
			Status: "completed",
			Items: []model.Item{
				{ID: "c1", Kind: "text", Phase: model.ItemPhaseCommentary, Text: "Let me check...", Status: "completed"},
				{ID: "t1", Kind: "tool", Title: "Read", Status: "completed"},
				{ID: "f1", Kind: "text", Phase: model.ItemPhaseFinal, Text: "Full checklist.", Status: "completed"},
				{ID: "t2", Kind: "tool", Title: "Background scan", Status: "completed"},
				{ID: "f2", Kind: "text", Phase: model.ItemPhaseFinal, Text: "Scan done, see above.", Status: "completed"},
			},
		},
	})
	want := "Full checklist.\n\nScan done, see above."
	if got != want {
		t.Fatalf("channelReply() = %q, want %q", got, want)
	}
}

func TestChannelAndFeishuRetainSubstantiveNonFinalRepliesAcrossTools(t *testing.T) {
	run := model.Run{
		Status: "completed",
		Items: []model.Item{
			{ID: "n1", Kind: "text", Text: "已完成抓取，接下来整理日报。", Status: "completed"},
			{ID: "t1", Kind: "tool", Title: "Read", Status: "completed"},
			{ID: "report", Kind: "text", Text: "### 投资趋势日报\n\n1. 核心结论 A\n2. 核心结论 B", Status: "completed"},
			{ID: "t2", Kind: "tool", Title: "Write daily.md", Status: "completed"},
			{ID: "closing", Kind: "text", Phase: model.ItemPhaseFinal, Text: "所有步骤已完成，日报已保存。", Status: "completed"},
		},
	}
	wantAnswer := "### 投资趋势日报\n\n1. 核心结论 A\n2. 核心结论 B\n\n所有步骤已完成，日报已保存。"
	if got := channelReply(channelDelivery{part: "answer", run: run}); got != wantAnswer {
		t.Fatalf("channelReply() = %q, want %q", got, wantAnswer)
	}
	if got := feishuRunLiveAnswer(run, feishuDeliveryMeta{}); got != wantAnswer {
		t.Fatalf("feishuRunLiveAnswer() = %q, want %q", got, wantAnswer)
	}
	entries, toolCount := feishuRunThinkingProjection(run, feishuDeliveryMeta{})
	if toolCount != 2 {
		t.Fatalf("feishuRunThinkingProjection toolCount = %d, want 2", toolCount)
	}
	joined := strings.Join(entries, "\n")
	if !strings.Contains(joined, "已完成抓取，接下来整理日报。") {
		t.Fatalf("expected short narration inside thinking projection, got %q", joined)
	}
	if strings.Contains(joined, "投资趋势日报") {
		t.Fatalf("substantive retained report must not duplicate inside thinking projection, got %q", joined)
	}
}
