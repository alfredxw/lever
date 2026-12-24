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

func TestSubtleNotificationActionDismissesLocallyWithoutSendingMessage(t *testing.T) {
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })

	exec, _ := seedWatchExecution(t, a, "notif-dismiss", "tok-notif-dismiss", "", false)
	auth := "Bearer tok-notif-dismiss"
	editableTrue := true

	// Populate session selection provider so reply-producing actions queue cleanly.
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

	emit := func(title, draft string) {
		t.Helper()
		if _, err := a.RunNotifyCLI(ctx, auth, RunNotifyInput{
			Inline: true,
			Title:  title,
			Body:   "依据详情",
			Payload: &model.NotificationPayload{
				Label:    "建议回复草稿",
				Text:     draft,
				Editable: &editableTrue,
			},
			Actions: []model.NotificationAction{
				{ID: "send", Label: "确认代发", Reply: "按草稿代发", Style: "primary"},
				{ID: "ignore", Label: "暂不回复", Reply: "暂不代发，本人自行处理或忽略此条（无需发消息）。", Style: "subtle"},
			},
		}); err != nil {
			t.Fatalf("RunNotifyCLI(%s): %v", title, err)
		}
	}

	emit("卡片 1", "草稿 1")
	emit("卡片 2", "草稿 2")
	emit("卡片 3", "草稿 3")
	emit("卡片 4", "草稿 4")
	emit("卡片 5", "草稿 5")
	emit("卡片 6", "草稿 6")

	persisted, err := a.Store.ReadRun(ctx, exec.run.ID, false)
	if err != nil {
		t.Fatalf("ReadRun: %v", err)
	}
	if len(persisted.Notifications) != 6 {
		t.Fatalf("expected 6 notifications, got %d", len(persisted.Notifications))
	}
	n1, n2, n3, n4, n5, n6 := persisted.Notifications[0], persisted.Notifications[1], persisted.Notifications[2], persisted.Notifications[3], persisted.Notifications[4], persisted.Notifications[5]

	countSessionRuns := func() int {
		t.Helper()
		var n int
		if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM runs WHERE session_id=?", exec.session.ID).Scan(&n); err != nil {
			t.Fatalf("count runs: %v", err)
		}
		return n
	}
	if got := countSessionRuns(); got != 1 {
		t.Fatalf("expected 1 initial run, got %d", got)
	}

	// 1. Clicking subtle "暂不回复" (even with legacy Reply text) dismisses locally with NO new run.
	dismissInput := model.NotificationActInput{
		CommandID: "cmd-dismiss-n1",
		Items:     []model.NotificationActItem{{NoticeID: n1.ID, ActionID: "ignore"}},
	}
	res, err := a.ActOnRunNotifications(ctx, exec.run.ID, dismissInput)
	if err != nil {
		t.Fatalf("silent dismiss n1: %v", err)
	}
	if !res.Dismissed {
		t.Fatalf("expected Dismissed=true, got %+v", res)
	}
	if res.Run.ID != exec.run.ID {
		t.Fatalf("expected compatibility Run to match sourceRun %s, got %s", exec.run.ID, res.Run.ID)
	}
	if got := countSessionRuns(); got != 1 {
		t.Fatalf("silent dismiss must not create a new run, got %d runs", got)
	}
	rec1 := res.SourceRun.Notifications[0].Acted
	if rec1 == nil || !rec1.Muted || rec1.RunID != "" || rec1.CommandID != "cmd-dismiss-n1" || rec1.Label != "暂不回复" {
		t.Fatalf("unexpected silent dismiss receipt: %+v", rec1)
	}
	// Active in-memory execution must stay synced with the receipt.
	exec.mu.Lock()
	memActed := exec.run.Notifications[0].Acted
	exec.mu.Unlock()
	if memActed == nil || !memActed.Muted || memActed.CommandID != "cmd-dismiss-n1" {
		t.Fatalf("expected active execution notification to sync receipt, got %+v", memActed)
	}

	// 2. Idempotent replay with same CommandID returns 200 with Dismissed=true and no new run.
	replay, err := a.ActOnRunNotifications(ctx, exec.run.ID, dismissInput)
	if err != nil {
		t.Fatalf("idempotent dismiss replay: %v", err)
	}
	if !replay.Dismissed || replay.SourceRun.Notifications[0].Acted == nil {
		t.Fatalf("unexpected replay result: %+v", replay)
	}
	if got := countSessionRuns(); got != 1 {
		t.Fatalf("replay created unexpected run: %d", got)
	}

	// 3. Reusing the same CommandID for a different item fails with 409 Conflict.
	var appErr *Error
	_, err = a.ActOnRunNotifications(ctx, exec.run.ID, model.NotificationActInput{
		CommandID: "cmd-dismiss-n1",
		Items:     []model.NotificationActItem{{NoticeID: n2.ID, ActionID: "ignore"}},
	})
	if err == nil || !errorsAs(err, &appErr) || appErr.Status != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for mismatched commandId reuse, got %v", err)
	}

	// 4. Distinct CommandID on already-dismissed card fails with 409 Conflict.
	_, err = a.ActOnRunNotifications(ctx, exec.run.ID, model.NotificationActInput{
		CommandID: "cmd-dismiss-n1-again",
		Items:     []model.NotificationActItem{{NoticeID: n1.ID, ActionID: "ignore"}},
	})
	if err == nil || !errorsAs(err, &appErr) || appErr.Status != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for duplicate dismiss, got %v", err)
	}

	// 5. Batch of multiple subtle actions with no notes/edits also dismisses locally.
	batchDismiss, err := a.ActOnRunNotifications(ctx, exec.run.ID, model.NotificationActInput{
		CommandID: "cmd-dismiss-batch",
		Items: []model.NotificationActItem{
			{NoticeID: n2.ID, ActionID: "ignore"},
			{NoticeID: n3.ID, ActionID: "ignore"},
		},
	})
	if err != nil {
		t.Fatalf("batch silent dismiss: %v", err)
	}
	if !batchDismiss.Dismissed || countSessionRuns() != 1 {
		t.Fatalf("expected batch silent dismiss with no new run, dismissed=%v runs=%d", batchDismiss.Dismissed, countSessionRuns())
	}
	if batchDismiss.SourceRun.Notifications[1].Acted == nil || batchDismiss.SourceRun.Notifications[2].Acted == nil {
		t.Fatalf("expected n2 and n3 to be stamped")
	}

	// 6. Mixed batch (1 primary + 1 subtle) sends ONLY the primary item while dismissing the subtle one atomically.
	mixed, err := a.ActOnRunNotifications(ctx, exec.run.ID, model.NotificationActInput{
		CommandID: "cmd-mixed-batch",
		Items: []model.NotificationActItem{
			{NoticeID: n4.ID, ActionID: "send", EditedText: "草稿 4"},
			{NoticeID: n5.ID, ActionID: "ignore"},
		},
	})
	if err != nil {
		t.Fatalf("mixed batch: %v", err)
	}
	if mixed.Dismissed || mixed.Run.ID == "" || mixed.Run.ID == exec.run.ID {
		t.Fatalf("expected mixed batch to create a follow-up run, got %+v", mixed)
	}
	if countSessionRuns() != 2 {
		t.Fatalf("expected exactly 2 runs after mixed batch, got %d", countSessionRuns())
	}
	if !strings.Contains(mixed.Run.Input, "按草稿代发") || !strings.Contains(mixed.Run.Input, "草稿 4") {
		t.Fatalf("expected primary item in mixed follow-up input, got:\n%s", mixed.Run.Input)
	}
	if strings.Contains(mixed.Run.Input, "暂不回复") || strings.Contains(mixed.Run.Input, "暂不代发") || strings.HasPrefix(mixed.Run.Input, "1. ") {
		t.Fatalf("dismissed subtle item should be omitted from follow-up input, got:\n%s", mixed.Run.Input)
	}
	if mixed.SourceRun.Notifications[3].Acted == nil || mixed.SourceRun.Notifications[3].Acted.RunID != mixed.Run.ID {
		t.Fatalf("expected n4 receipt linked to follow-up run, got %+v", mixed.SourceRun.Notifications[3].Acted)
	}
	if mixed.SourceRun.Notifications[4].Acted == nil || !mixed.SourceRun.Notifications[4].Acted.Muted || mixed.SourceRun.Notifications[4].Acted.RunID != "" {
		t.Fatalf("expected n5 receipt muted with empty runId, got %+v", mixed.SourceRun.Notifications[4].Acted)
	}

	// 7. Clicking subtle WITH an explicit user note still sends the message so user input is never lost.
	withNote, err := a.ActOnRunNotifications(ctx, exec.run.ID, model.NotificationActInput{
		CommandID: "cmd-subtle-note",
		Items:     []model.NotificationActItem{{NoticeID: n6.ID, ActionID: "ignore", Note: "帮我记下下周一再问"}},
	})
	if err != nil {
		t.Fatalf("subtle with note: %v", err)
	}
	if withNote.Dismissed || withNote.Run.ID == exec.run.ID || !strings.Contains(withNote.Run.Input, "帮我记下下周一再问") {
		t.Fatalf("expected subtle action with explicit note to send follow-up, got dismissed=%v input=%q", withNote.Dismissed, withNote.Run.Input)
	}
}

func TestAcknowledgePlainAndErrorNotificationsAndMidRunConvergence(t *testing.T) {
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })

	// Part 1: Plain info + error notice acknowledgment on a completed run.
	exec1, _ := seedWatchExecution(t, a, "notif-ack-done", "tok-notif-ack-done", "", false)
	auth1 := "Bearer tok-notif-ack-done"
	if _, err := a.RunNotifyCLI(ctx, auth1, RunNotifyInput{
		Title: "走查结论",
		Body:  "共核对 3 项小问题",
	}); err != nil {
		t.Fatalf("RunNotifyCLI plain #1: %v", err)
	}
	if _, err := a.RunNotifyCLI(ctx, auth1, RunNotifyInput{
		Title: "告警提示",
		Body:  "出现一次短暂超时",
		Error: true,
	}); err != nil {
		t.Fatalf("RunNotifyCLI error #2: %v", err)
	}

	// Mark run completed so unreadSequence advances.
	exec1.mu.Lock()
	exec1.run.Status = "completed"
	exec1.run.FinishedAt = now()
	exec1.finished = true
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		return store.SaveRunSnapshot(tx, &exec1.run)
	}); err != nil {
		exec1.mu.Unlock()
		t.Fatalf("save completed exec1: %v", err)
	}
	exec1.mu.Unlock()

	run1, err := a.Store.ReadRun(ctx, exec1.run.ID, false)
	if err != nil {
		t.Fatalf("ReadRun exec1: %v", err)
	}
	if len(run1.Notifications) != 2 || run1.UnreadSequence <= 0 {
		t.Fatalf("expected 2 notifications and unreadSequence > 0, got %+v", run1)
	}
	plainNotice, errNotice := run1.Notifications[0], run1.Notifications[1]

	// Reject ack with non-empty note.
	var appErr *Error
	if _, err := a.ActOnRunNotifications(ctx, run1.ID, model.NotificationActInput{
		CommandID: "cmd-ack-invalid-note",
		Items:     []model.NotificationActItem{{NoticeID: plainNotice.ID, ActionID: "ack", Note: "extra"}},
	}); err == nil || !errorsAs(err, &appErr) || appErr.Status != http.StatusBadRequest {
		t.Fatalf("expected 400 for ack with note, got %v", err)
	}

	// Ack plain notice only -> dismissed locally, NO follow-up run, session stays UNREAD because errNotice is still unacted!
	ack1Input := model.NotificationActInput{
		CommandID: "cmd-ack-plain-1",
		Items:     []model.NotificationActItem{{NoticeID: plainNotice.ID, ActionID: "ack"}},
	}
	res1, err := a.ActOnRunNotifications(ctx, run1.ID, ack1Input)
	if err != nil {
		t.Fatalf("ack plain notice: %v", err)
	}
	if !res1.Dismissed || res1.SourceRun.Notifications[0].Acted == nil || res1.SourceRun.Notifications[0].Acted.ActionID != "ack" || !res1.SourceRun.Notifications[0].Acted.Muted {
		t.Fatalf("unexpected ack receipt: %+v", res1)
	}
	// Idempotent replay succeeds.
	if replay, err := a.ActOnRunNotifications(ctx, run1.ID, ack1Input); err != nil || !replay.Dismissed {
		t.Fatalf("idempotent ack replay failed: %+v err=%v", replay, err)
	}
	conv1, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id=?", exec1.session.ID)
	if err != nil {
		t.Fatalf("read conv1: %v", err)
	}
	if conv1.ReadSequence >= run1.UnreadSequence {
		t.Fatalf("partial ack must not mark session read while error notice remains unacted: read=%d unread=%d", conv1.ReadSequence, run1.UnreadSequence)
	}

	// Ack error notice -> now all notifications are acked, so run1 becomes read!
	res2, err := a.ActOnRunNotifications(ctx, run1.ID, model.NotificationActInput{
		CommandID: "cmd-ack-error-2",
		Items:     []model.NotificationActItem{{NoticeID: errNotice.ID, ActionID: "ack"}},
	})
	if err != nil {
		t.Fatalf("ack error notice: %v", err)
	}
	if !res2.Dismissed || res2.SourceRun.Notifications[1].Acted == nil || res2.SourceRun.Notifications[1].Acted.ActionID != "ack" {
		t.Fatalf("unexpected error ack receipt: %+v", res2)
	}
	conv1After, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id=?", exec1.session.ID)
	if err != nil {
		t.Fatalf("read conv1 after: %v", err)
	}
	if conv1After.ReadSequence < run1.UnreadSequence {
		t.Fatalf("expected session readSequence >= %d after all notices acked, got %d", run1.UnreadSequence, conv1After.ReadSequence)
	}

	// Part 2: Mid-run ack before run completion auto-converges unread on terminal commit.
	exec2, _ := seedWatchExecution(t, a, "notif-ack-midrun", "tok-notif-ack-midrun", "", false)
	auth2 := "Bearer tok-notif-ack-midrun"
	if _, err := a.RunNotifyCLI(ctx, auth2, RunNotifyInput{
		Title: "阶段汇报",
		Body:  "走查完成，无阻断问题",
	}); err != nil {
		t.Fatalf("RunNotifyCLI midrun: %v", err)
	}
	midRun, err := a.Store.ReadRun(ctx, exec2.run.ID, false)
	if err != nil || len(midRun.Notifications) != 1 {
		t.Fatalf("ReadRun midrun: %+v err=%v", midRun, err)
	}
	if _, err := a.ActOnRunNotifications(ctx, midRun.ID, model.NotificationActInput{
		CommandID: "cmd-ack-midrun",
		Items:     []model.NotificationActItem{{NoticeID: midRun.Notifications[0].ID, ActionID: "ack"}},
	}); err != nil {
		t.Fatalf("ack midrun: %v", err)
	}

	// Complete the run and run acknowledgeActedNotificationsTx in the terminal tx.
	exec2.mu.Lock()
	exec2.run.Status = "completed"
	exec2.run.FinishedAt = now()
	exec2.finished = true
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := store.SaveRunSnapshot(tx, &exec2.run); err != nil {
			return err
		}
		return acknowledgeActedNotificationsTx(ctx, tx, exec2.run)
	}); err != nil {
		exec2.mu.Unlock()
		t.Fatalf("complete exec2: %v", err)
	}
	exec2.mu.Unlock()

	doneMidRun, err := a.Store.ReadRun(ctx, exec2.run.ID, false)
	if err != nil {
		t.Fatalf("ReadRun doneMidRun: %v", err)
	}
	conv2, err := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id=?", exec2.session.ID)
	if err != nil {
		t.Fatalf("read conv2: %v", err)
	}
	if doneMidRun.UnreadSequence <= 0 || conv2.ReadSequence < doneMidRun.UnreadSequence {
		t.Fatalf("expected mid-run acked notification to auto-converge read on completion: read=%d unread=%d", conv2.ReadSequence, doneMidRun.UnreadSequence)
	}

	// Part 3: Mid-run ack followed by a second unacted notification does NOT auto-mark read on finish.
	exec3, _ := seedWatchExecution(t, a, "notif-ack-then-new", "tok-notif-ack-then-new", "", false)
	auth3 := "Bearer tok-notif-ack-then-new"
	if _, err := a.RunNotifyCLI(ctx, auth3, RunNotifyInput{Title: "通知 1", Body: "第一条"}); err != nil {
		t.Fatalf("RunNotifyCLI #1: %v", err)
	}
	r3, _ := a.Store.ReadRun(ctx, exec3.run.ID, false)
	if _, err := a.ActOnRunNotifications(ctx, r3.ID, model.NotificationActInput{
		CommandID: "cmd-ack-r3-n1",
		Items:     []model.NotificationActItem{{NoticeID: r3.Notifications[0].ID, ActionID: "ack"}},
	}); err != nil {
		t.Fatalf("ack r3 n1: %v", err)
	}
	if _, err := a.RunNotifyCLI(ctx, auth3, RunNotifyInput{Title: "通知 2", Body: "后续新增结论"}); err != nil {
		t.Fatalf("RunNotifyCLI #2: %v", err)
	}
	exec3.mu.Lock()
	exec3.run.Status = "completed"
	exec3.run.FinishedAt = now()
	exec3.finished = true
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := store.SaveRunSnapshot(tx, &exec3.run); err != nil {
			return err
		}
		return acknowledgeActedNotificationsTx(ctx, tx, exec3.run)
	}); err != nil {
		exec3.mu.Unlock()
		t.Fatalf("complete exec3: %v", err)
	}
	exec3.mu.Unlock()

	doneR3, _ := a.Store.ReadRun(ctx, exec3.run.ID, false)
	conv3, _ := store.Get[model.Conversation](ctx, a.Store.ReadDB(), "SELECT activity FROM sessions WHERE id=?", exec3.session.ID)
	if conv3.ReadSequence >= doneR3.UnreadSequence {
		t.Fatalf("new unacted notification before finish must remain unread: read=%d unread=%d", conv3.ReadSequence, doneR3.UnreadSequence)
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
