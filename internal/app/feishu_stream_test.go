package app

import (
	"strings"
	"testing"
	"time"

	"lever/internal/model"
)

func TestFeishuCardMentionSummary(t *testing.T) {
	a := &App{}
	a.rememberFeishuUserLocked("bot", model.FeishuContact{OpenID: "ou_user", Name: "汪汪汪"})
	const body = "<at id=ou_user></at> 你好"
	for _, tc := range []struct{ body, want string }{
		{body, "@汪汪汪 你好"},
		{body + "\n" + `<at user_id="ou_other">小李</at> <at id=all></at>`, "@汪汪汪 你好 @小李 @所有人"},
		{"<at id=ou_unknown></at> 你好", "@群成员 你好"},
		{strings.Repeat("字", 58) + body, strings.Repeat("字", 58) + "@汪…"},
	} {
		if got := a.feishuCardSummary("bot", tc.body); got != tc.want {
			t.Errorf("summary = %q, want %q", got, tc.want)
		}
	}
	if got := a.feishuCardSummary("other", body); got != "@群成员 你好" {
		t.Errorf("cross-bot summary = %q", got)
	}
	run := model.Run{Items: []model.Item{{Kind: "text", Text: "你好"}}}
	meta := feishuDeliveryMeta{ChatType: "group", ReplyStyle: "card", ReplyMention: "requester", RemoteUserID: "ou_user"}
	live := a.feishuBuildLiveCardSpec("bot", run, meta, time.Now())
	if live.Answer != body || live.Summary != "@汪汪汪 你好" {
		t.Fatalf("unexpected live card: %+v", live)
	}
	spec := a.feishuBuildFinalCardSpec("bot", model.Run{}, feishuDeliveryMeta{}, body, time.Now())
	if spec.Answer != body || spec.Summary != "@汪汪汪 你好" {
		t.Fatalf("unexpected card: %+v", spec)
	}
}
