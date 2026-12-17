package app

import (
	"database/sql"
	"net/http"
	"strings"
	"testing"

	"lever/internal/model"
	"lever/internal/store"
)

func TestRunNotifyWithActionsAndBatchAct(t *testing.T) {
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })

	exec, _ := seedWatchExecution(t, a, "notif-batch", "tok-notif-batch", "", false)
	auth := "Bearer tok-notif-batch"

	editableTrue := true
	editableFalse := false

	// Emit 3 notifications in one run: two custom action cards + one legacy plain notice.
	if _, err := a.RunNotifyCLI(ctx, auth, RunNotifyInput{
		Inline: true,
		Title:  "询问环境变量（测 KMS）",
		Body:   "本地代码线索：3 个 Task Agent 读 TOS_AK",
		Badge:  "飞书巡检",
		Meta:   []string{"私聊 · 李昊", "10:43"},
		Payload: &model.NotificationPayload{
			Label:    "建议回复",
			Text:     "原始草稿文案",
			Editable: &editableTrue,
		},
		Actions: []model.NotificationAction{
			{ID: "send", Label: "代发回复", Reply: "按文案代发给李昊", Style: "primary"},
			{ID: "ignore", Label: "暂不回复", Reply: "跳过李昊这条", Style: "subtle"},
		},
	}); err != nil {
		t.Fatalf("RunNotifyCLI #1: %v", err)
	}

	if _, err := a.RunNotifyCLI(ctx, auth, RunNotifyInput{
		Title: "20% 灰度观测满 15 分钟",
		Body:  "P99 42ms，错误率 0%",
		Badge: "灰度发布",
		Meta:  []string{"riskclaw-api"},
		Payload: &model.NotificationPayload{
			Label:    "只读快照",
			Text:     "canary=20%",
			Editable: &editableFalse,
		},
		Actions: []model.NotificationAction{
			{ID: "rollout-50", Label: "推进至 50%", Reply: "推进灰度至 50%", Style: "primary"},
			{ID: "rollback", Label: "立即回滚", Reply: "立即回滚", Style: "danger"},
		},
	}); err != nil {
		t.Fatalf("RunNotifyCLI #2: %v", err)
	}

	if _, err := a.RunNotifyCLI(ctx, auth, RunNotifyInput{
		Title: "普通旧版通知（无预设动作）",
		Body:  "请确认是否跟进",
	}); err != nil {
		t.Fatalf("RunNotifyCLI #3: %v", err)
	}

	persisted, err := a.Store.ReadRun(ctx, exec.run.ID, false)
	if err != nil {
		t.Fatalf("ReadRun: %v", err)
	}
	if len(persisted.Notifications) != 3 {
		t.Fatalf("expected 3 notifications, got %d", len(persisted.Notifications))
	}
	n1, n2, n3 := persisted.Notifications[0], persisted.Notifications[1], persisted.Notifications[2]
	if !n1.Inline || n2.Inline || n3.Inline {
		t.Fatal("inline presentation must be persisted per notification")
	}
	if n1.Badge != "飞书巡检" || len(n1.Meta) != 2 || n1.Payload == nil || len(n1.Actions) != 2 {
		t.Fatalf("unexpected rich notification #1: %+v", n1)
	}
	if text := RunOutputText(persisted); !strings.Contains(text, n1.Body) || strings.Count(text, n1.Payload.Text) != 1 ||
		strings.Contains(text, n1.Actions[0].Reply) || strings.Contains(text, n2.Body) {
		t.Fatalf("unexpected inline report: %q", text)
	}

	// Editing a read-only payload must fail with 400.
	_, err = a.ActOnRunNotifications(ctx, exec.run.ID, model.NotificationActInput{
		CommandID: "cmd-ro-fail",
		Items: []model.NotificationActItem{
			{NoticeID: n2.ID, ActionID: "rollout-50", EditedText: "tampered=100%"},
		},
	})
	var appErr *Error
	if err == nil || !errorsAs(err, &appErr) || appErr.Status != http.StatusBadRequest {
		t.Fatalf("expected 400 for read-only payload edit, got %v", err)
	}

	_, err = a.ActOnRunNotifications(ctx, exec.run.ID, model.NotificationActInput{
		CommandID: "cmd-empty-draft",
		Items:     []model.NotificationActItem{{NoticeID: n1.ID, ActionID: "send", EditedText: "  "}},
	})
	if err == nil || !errorsAs(err, &appErr) || appErr.Status != http.StatusBadRequest {
		t.Fatalf("expected cleared draft to be rejected, got %v", err)
	}

	// Populate session selection provider (seedWatchExecution leaves it blank) and keep
	// the source run active so follow-up messages queue cleanly without spawning a runtime.
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		curSess, err := store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", exec.session.ID)
		if err != nil {
			return err
		}
		curSess.Selection.Provider = exec.profile.Provider
		_, err = tx.Exec("UPDATE sessions SET data=? WHERE id=?", store.JSON(curSess), curSess.ID)
		return err
	}); err != nil {
		t.Fatalf("seed session selection: %v", err)
	}

	// Batch act on n1 (with locally edited payload + note) and n2 in ONE call.
	batchInput := model.NotificationActInput{
		CommandID: "cmd-batch-1",
		Items: []model.NotificationActItem{
			{NoticeID: n1.ID, ActionID: "send", EditedText: "本地微调后的草稿", Note: "语气轻松些"},
			{NoticeID: n2.ID, ActionID: "rollout-50"},
		},
		Note: "两项同步推进",
	}
	res, err := a.ActOnRunNotifications(ctx, exec.run.ID, batchInput)
	if err != nil {
		t.Fatalf("ActOnRunNotifications batch: %v", err)
	}
	if res.Run.ID == "" || res.Run.ID == exec.run.ID {
		t.Fatalf("expected new follow-up run ID, got %+v", res.Run)
	}
	if !strings.Contains(res.Run.Input, "1. [飞书巡检] 询问环境变量（测 KMS） → 代发回复") ||
		!strings.Contains(res.Run.Input, "本地微调后的草稿") ||
		!strings.Contains(res.Run.Input, "语气轻松些") ||
		!strings.Contains(res.Run.Input, "2. [灰度发布] 20% 灰度观测满 15 分钟 → 推进至 50%") ||
		!strings.Contains(res.Run.Input, "两项同步推进") {
		t.Fatalf("unexpected merged batch input:\n%s", res.Run.Input)
	}
	if res.Run.Quote == nil || res.Run.Quote.RunID != exec.run.ID {
		t.Fatalf("expected quote referencing source run, got %+v", res.Run.Quote)
	}
	if res.SourceRun.Notifications[0].Acted == nil || res.SourceRun.Notifications[1].Acted == nil {
		t.Fatalf("expected n1 and n2 to have Acted receipts, got %+v", res.SourceRun.Notifications)
	}
	if res.SourceRun.Notifications[0].Acted.RunID != res.Run.ID || res.SourceRun.Notifications[1].Acted.RunID != res.Run.ID {
		t.Fatalf("expected both receipts to reference merged run %s", res.Run.ID)
	}
	if res.SourceRun.Notifications[2].Acted != nil {
		t.Fatalf("expected n3 to remain unacted, got %+v", res.SourceRun.Notifications[2].Acted)
	}

	// Idempotent retry with identical CommandID returns the exact same run without creating another.
	replay, err := a.ActOnRunNotifications(ctx, exec.run.ID, batchInput)
	if err != nil {
		t.Fatalf("idempotent replay failed: %v", err)
	}
	if replay.Run.ID != res.Run.ID {
		t.Fatalf("expected idempotent replay to return run %s, got %s", res.Run.ID, replay.Run.ID)
	}

	// Second distinct attempt targeting an already-acted card must fail with 409 and NOT stamp n3.
	_, err = a.ActOnRunNotifications(ctx, exec.run.ID, model.NotificationActInput{
		CommandID: "cmd-dup-conflict",
		Items: []model.NotificationActItem{
			{NoticeID: n1.ID, ActionID: "send"},
			{NoticeID: n3.ID, Note: "顺便回复第三条"},
		},
	})
	if err == nil || !errorsAs(err, &appErr) || appErr.Status != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for duplicate execution, got %v", err)
	}
	afterConflict, err := a.Store.ReadRun(ctx, exec.run.ID, false)
	if err != nil {
		t.Fatalf("ReadRun after conflict: %v", err)
	}
	if afterConflict.Notifications[2].Acted != nil {
		t.Fatalf("expected rolled-back transaction to leave n3 unacted")
	}

	// Acting on legacy plain notice n3 with custom note succeeds.
	plainRes, err := a.ActOnRunNotifications(ctx, exec.run.ID, model.NotificationActInput{
		CommandID: "cmd-plain-n3",
		Items: []model.NotificationActItem{
			{NoticeID: n3.ID, Note: "好的，这条帮我跟进一下"},
		},
	})
	if err != nil {
		t.Fatalf("ActOnRunNotifications plain notice: %v", err)
	}
	if plainRes.Run.Input != "好的，这条帮我跟进一下" {
		t.Fatalf("unexpected plain notice reply text: %q", plainRes.Run.Input)
	}
	if plainRes.SourceRun.Notifications[2].Acted == nil || plainRes.SourceRun.Notifications[2].Acted.ActionID != "reply" {
		t.Fatalf("expected n3 receipt with actionId=reply, got %+v", plainRes.SourceRun.Notifications[2].Acted)
	}

	// Concurrent snapshot save without Acted in memory must preserve persisted Acted receipts.
	stale := persisted
	stale.Status = "completed"
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		return store.SaveRunSnapshot(tx, &stale)
	}); err != nil {
		t.Fatalf("SaveRunSnapshot with stale notifications: %v", err)
	}
	finalRun, err := a.Store.ReadRun(ctx, exec.run.ID, false)
	if err != nil {
		t.Fatalf("ReadRun final: %v", err)
	}
	for i, n := range finalRun.Notifications {
		if n.Acted == nil {
			t.Fatalf("expected notification #%d Acted receipt to be preserved across stale snapshot save", i)
		}
	}
}

func errorsAs(err error, target **Error) bool {
	if err == nil {
		return false
	}
	if e, ok := err.(*Error); ok {
		*target = e
		return true
	}
	return false
}
