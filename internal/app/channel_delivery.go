package app

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"lever/internal/model"
	"lever/internal/plugin"
	larkbot "lever/internal/plugin/builtin/lark-bot"
	"lever/internal/store"
)

type channelDelivery struct {
	run       model.Run
	part      string
	messageID string
	requestID string
	attempts  int
}

var (
	localHomePathRe = regexp.MustCompile(`(/(?:Users|home)/[^/\s"'` + "`" + `<>]+|[A-Za-z]:\\Users\\[^\\\s"'` + "`" + `<>]+)`)
	localAddrRe     = regexp.MustCompile(`https?://(?:localhost|127\.0\.0\.1|0\.0\.0\.0|10\.\d{1,3}\.\d{1,3}\.\d{1,3}|192\.168\.\d{1,3}\.\d{1,3}|172\.(?:1[6-9]|2\d|3[01])\.\d{1,3}\.\d{1,3})(?::\d+)?`)
	feishuAtTagRe   = regexp.MustCompile(`<at\b[^>]*>.*?</at>`)

	channelRetryMu     sync.RWMutex
	channelRetryDelays = []time.Duration{3 * time.Second, 15 * time.Second, 60 * time.Second}
)

// SetChannelRetryDelays overrides automatic channel delivery retry backoff
// delays (intended for tests) and returns a restore function.
func SetChannelRetryDelays(delays []time.Duration) func() {
	channelRetryMu.Lock()
	prev := append([]time.Duration(nil), channelRetryDelays...)
	channelRetryDelays = append([]time.Duration(nil), delays...)
	channelRetryMu.Unlock()
	return func() {
		channelRetryMu.Lock()
		channelRetryDelays = prev
		channelRetryMu.Unlock()
	}
}

func channelRetryDelay(attempt int) (time.Duration, bool) {
	channelRetryMu.RLock()
	defer channelRetryMu.RUnlock()
	if attempt < 0 || attempt >= len(channelRetryDelays) {
		return 0, false
	}
	return channelRetryDelays[attempt], true
}

func lookupSessionChannelTarget(ctx context.Context, q store.Queryer, chat model.Chat, sessionID string, preferredRunIDs []string, fallbackToSession bool) *delegationWakeChannel {
	effectiveChannel := chat.Channel
	if effectiveChannel == "" && sessionID != "" {
		_ = q.QueryRowContext(ctx, "SELECT COALESCE(json_extract(data,'$.channel.channel'),'') FROM sessions WHERE id=?", sessionID).Scan(&effectiveChannel)
	}
	var runID, bindingID, messageID string
	for i := len(preferredRunIDs) - 1; i >= 0; i-- {
		pid := preferredRunIDs[i]
		if pid == "" {
			continue
		}
		if err := q.QueryRowContext(ctx, `SELECT run_id, binding_id, message_id FROM channel_deliveries
WHERE run_id=? AND part='answer' LIMIT 1`, pid).Scan(&runID, &bindingID, &messageID); err == nil && bindingID != "" {
			break
		}
	}
	if bindingID == "" && fallbackToSession && sessionID != "" {
		_ = q.QueryRowContext(ctx, `SELECT d.run_id, d.binding_id, d.message_id FROM channel_deliveries d
JOIN runs r ON r.id=d.run_id
WHERE r.session_id=? AND d.part='answer'
ORDER BY r.sequence DESC LIMIT 1`, sessionID).Scan(&runID, &bindingID, &messageID)
	}
	if bindingID == "" {
		return nil
	}
	out := &delegationWakeChannel{
		bindingID: bindingID,
		messageID: messageID,
	}
	_ = q.QueryRowContext(ctx, "SELECT COALESCE(json_extract(data,'$.channelPrompt'),'') FROM runs WHERE id=?", runID).Scan(&out.prompt)
	if effectiveChannel == larkbot.ChannelID {
		if meta, err := store.Get[feishuDeliveryMeta](ctx, q, "SELECT data FROM feishu_delivery_meta WHERE run_id=?", runID); err == nil {
			meta.ReactionAck = false
			meta.ReactionID = ""
			meta.ContextPending = false
			meta.StreamCardID = ""
			meta.StreamMessageID = ""
			meta.StreamRootID = ""
			meta.StreamThreadID = ""
			out.feishuMeta = &meta
		}
		return out
	}
	if meta, err := store.Get[feishuDeliveryMeta](ctx, q, "SELECT data FROM feishu_delivery_meta WHERE run_id=?", runID); err == nil && meta.BotID != "" {
		meta.ReactionAck = false
		meta.ReactionID = ""
		meta.ContextPending = false
		meta.StreamCardID = ""
		meta.StreamMessageID = ""
		meta.StreamRootID = ""
		meta.StreamThreadID = ""
		out.feishuMeta = &meta
		return out
	}
	if meta, err := store.Get[botDeliveryMeta](ctx, q, "SELECT data FROM bot_channel_delivery_meta WHERE run_id=?", runID); err == nil && meta.PluginID != "" {
		meta.Reaction = ""
		meta.ReactionDone = ""
		meta.ContextPending = false
		meta.StreamMessageID = ""
		out.botMeta = &meta
		return out
	}
	var turn personalTurn
	var replyMode string
	if err := q.QueryRowContext(ctx, `SELECT binding, chat, conversation, thread, command, signature, chat_name, reply_mode
FROM personal_channel_turns WHERE run_id=?`, runID).Scan(
		&turn.binding, &turn.remoteChat, &turn.conversation, &turn.thread, &turn.command, &turn.signature, &turn.chatName, &replyMode,
	); err == nil && turn.binding != "" {
		turn.replyMode = model.PersonalChannelReplyMode(replyMode)
		if turn.replyMode == model.PersonalChannelReplyLever {
			return nil
		}
		turn.needsContext = false
		turn.reaction = ""
		out.personalTurn = &turn
		return out
	}
	return nil
}

func requireLocalTurn(ctx context.Context, tx *sql.Tx, runID, reason string) error {
	var fromChannel bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM channel_deliveries WHERE run_id=?)", runID).Scan(&fromChannel); err != nil {
		return err
	}
	if fromChannel {
		return conflict(reason)
	}
	return nil
}

func (a *App) runChannelDeliveries(runtime *channelRuntime) {
	changed, unsubscribe := a.Store.Subscribe()
	defer unsubscribe()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for runtime.ctx.Err() == nil {
		a.mu.Lock()
		if a.feishu.runtimes[runtime.botID] != runtime {
			a.mu.Unlock()
			return
		}
		_, cfg := a.findFeishuBotLocked(runtime.botID)
		bindingID := ""
		if cfg != nil {
			bindingID = cfg.ID
		}
		delivery, err := a.claimChannelDeliveryLocked(runtime.ctx, bindingID)
		retryWait := time.Duration(0)
		if err == nil && delivery.run.ID == "" && bindingID != "" {
			retryWait = a.nextChannelDeliveryDelay(runtime.ctx, bindingID)
		}
		a.mu.Unlock()
		if err != nil && runtime.ctx.Err() == nil {
			slog.Error("claim channel reply", "bot", runtime.botID, "error", err)
		}
		if delivery.run.ID != "" {
			a.deliverChannelReply(runtime, delivery)
			continue
		}
		if retryWait > 0 && retryWait < 5*time.Second {
			timer := time.NewTimer(retryWait)
			select {
			case <-runtime.ctx.Done():
				timer.Stop()
				return
			case <-changed:
				timer.Stop()
			case <-timer.C:
			}
			continue
		}
		select {
		case <-runtime.ctx.Done():
			return
		case <-changed:
		case <-tick.C:
		}
	}
}

func (a *App) nextChannelDeliveryDelay(ctx context.Context, bindingID string) time.Duration {
	var nextAt sql.NullInt64
	nowMs := time.Now().UnixMilli()
	err := a.Store.ReadDB().QueryRowContext(ctx, `
SELECT MIN(d.next_retry_at) FROM channel_deliveries d JOIN runs r ON r.id=d.run_id
WHERE d.binding_id=? AND d.status='pending' AND d.next_retry_at>? AND (
  (d.part='request' AND r.status='waiting_user') OR
  (d.part='answer' AND r.status IN ('completed','failed','cancelled','interrupted','unknown') AND coalesce(json_extract(r.data,'$.resumeAfterShutdown'),0)=0)
)`, bindingID, nowMs).Scan(&nextAt)
	if err != nil || !nextAt.Valid {
		return 0
	}
	wait := time.Duration(nextAt.Int64-nowMs) * time.Millisecond
	if wait < time.Millisecond {
		return time.Millisecond
	}
	return wait
}

func (a *App) claimChannelDeliveryLocked(ctx context.Context, bindingID string) (channelDelivery, error) {
	var d channelDelivery
	if bindingID == "" {
		return d, nil
	}
	var runID string
	nowMs := time.Now().UnixMilli()
	err := a.Store.ReadDB().QueryRowContext(ctx, `
SELECT d.run_id, d.part, d.message_id, d.attempts FROM channel_deliveries d JOIN runs r ON r.id=d.run_id
WHERE d.binding_id=? AND d.status='pending' AND d.next_retry_at<=? AND (
  (d.part='request' AND r.status='waiting_user') OR
  (d.part='answer' AND r.status IN ('completed','failed','cancelled','interrupted','unknown') AND coalesce(json_extract(r.data,'$.resumeAfterShutdown'),0)=0)
)
ORDER BY r.sequence LIMIT 1`, bindingID, nowMs).Scan(&runID, &d.part, &d.messageID, &d.attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return d, nil
	}
	if err != nil {
		return d, err
	}
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		run, err := store.Get[model.Run](ctx, tx, "SELECT data FROM runs WHERE id=?", runID)
		if err != nil {
			return err
		}
		// Request resolution can race with the initial query.
		if d.part == "request" {
			if run.Status != "waiting_user" {
				return nil
			}
			_ = tx.QueryRowContext(ctx, "SELECT id FROM requests WHERE run_id=? AND status='pending' ORDER BY rowid DESC LIMIT 1", runID).Scan(&d.requestID)
		}
		if err := setChannelDelivery(ctx, tx, run, d.part, "sending"); err != nil {
			return err
		}
		d.run = run
		return nil
	})
	if err != nil {
		return channelDelivery{}, err
	}
	return d, nil
}

func (a *App) deliverChannelReply(runtime *channelRuntime, d channelDelivery) {
	var meta feishuDeliveryMeta
	hasMeta := false
	if loaded, err := store.Get[feishuDeliveryMeta](runtime.ctx, a.Store.ReadDB(), "SELECT data FROM feishu_delivery_meta WHERE run_id=?", d.run.ID); err == nil {
		meta = loaded
		hasMeta = true
	}

	replyText := feishuReplyText(d, meta)
	if meta.HideLocal {
		replyText = redactLocalAddresses(replyText)
	}
	if d.part == "answer" {
		replyText = applyReplyMentionPolicy(replyText, meta)
	}

	deliveryID := d.run.ID + "-" + d.part
	if d.part == "request" && d.requestID != "" {
		deliveryID = d.requestID + "-request"
	}

	opts := buildFeishuSendOptions(d.messageID, deliveryID, replyText, meta.ReplyStyle == "card", meta, hasMeta)

	var liveState feishuStreamFinalState
	if d.part == "answer" && runtime.streams != nil {
		liveState, _ = runtime.streams.takeForFinal(d.run.ID)
	}
	if d.part == "answer" {
		if liveState.cardID == "" {
			liveState.cardID = meta.StreamCardID
		}
		if liveState.messageID == "" {
			liveState.messageID = meta.StreamMessageID
			liveState.rootID = meta.StreamRootID
			liveState.threadID = meta.StreamThreadID
		}
	}

	receipt, err := a.settleFeishuDelivery(runtime, d, meta, opts, replyText, liveState)
	if err != nil {
		slog.Warn("deliver Feishu channel reply failed", "bot", runtime.botID, "run", d.run.ID, "part", d.part, "attempt", d.attempts+1, "error", err)
	}

	// Swap or keep reaction ack best-effort when answer delivery finishes.
	if err == nil && d.part == "answer" && runtime.bot != nil {
		doneEmoji := meta.ReactionDone
		if doneEmoji == "" && meta.ReactionAck && meta.ReactionEmoji == "" {
			doneEmoji = "DONE"
		}
		if doneEmoji != "" && doneEmoji != meta.ReactionEmoji {
			rctx, rcancel := context.WithTimeout(runtime.ctx, 6*time.Second)
			if meta.ReactionID != "" {
				if rerr := runtime.bot.DeleteReaction(rctx, d.messageID, meta.ReactionID); rerr != nil {
					slog.Warn("delete Feishu ack reaction failed", "bot", runtime.botID, "error", rerr)
				}
			}
			if _, rerr := runtime.bot.AddReaction(rctx, d.messageID, doneEmoji); rerr != nil {
				slog.Warn("add Feishu completion reaction failed", "bot", runtime.botID, "emoji", doneEmoji, "error", rerr)
			}
			rcancel()
		}
	}

	status := "sent"
	nextAttempts := d.attempts
	nextRetryAt := int64(0)
	if errors.Is(err, plugin.ChannelDeliveryUnknown) {
		status = "unknown"
	} else if err != nil {
		if delay, ok := channelRetryDelay(d.attempts); ok && larkbot.IsRetryableError(err) {
			status = "pending"
			nextAttempts = d.attempts + 1
			nextRetryAt = time.Now().Add(delay).UnixMilli()
		} else {
			status = "failed"
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a.mu.Lock()
	defer a.mu.Unlock()
	bindingID := ""
	var botCfg *feishuBotConfig
	if _, cfg := a.findFeishuBotLocked(runtime.botID); cfg != nil {
		bindingID = cfg.ID
		cp := *cfg
		botCfg = &cp
	}
	if err == nil && d.part == "answer" && receipt.MessageID != "" && botCfg != nil {
		remoteChat := meta.RemoteChatID
		if remoteChat == "" {
			remoteChat = botCfg.Binding.ChatID
		}
		a.cacheFeishuMessageLocked(runtime.botID, feishuCachedMessage{
			MessageID:  receipt.MessageID,
			ChatID:     remoteChat,
			RootID:     receipt.RootID,
			ParentID:   d.messageID,
			ThreadID:   receipt.ThreadID,
			SenderID:   botCfg.AppID,
			SenderName: botCfg.displayTitle(),
			SenderType: "app",
			Text:       replyText,
			FromSelf:   true,
		})
	}
	saveErr := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if err == nil && d.part == "answer" && hasMeta && shouldTrackFeishuReceiptRoot(meta) &&
			receipt.RootID != "" && d.run.ChatID != "" && d.run.SessionID != "" {
			var sessionExists bool
			if serr := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE id=? AND chat_id=?)", d.run.SessionID, d.run.ChatID).Scan(&sessionExists); serr == nil && sessionExists {
				if rerr := upsertFeishuRoute(ctx, tx, runtime.botID, "session", meta.RemoteChatID+":"+receipt.RootID, d.run.ChatID, d.run.SessionID, now()); rerr != nil {
					return rerr
				}
			}
		}
		if err != nil && (status == "failed" || status == "pending") {
			var stillBound bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM channel_deliveries WHERE run_id=? AND part=? AND binding_id=? AND status='sending')",
				d.run.ID, d.part, bindingID).Scan(&stillBound); err != nil {
				return err
			}
			if !stillBound {
				status = "cancelled"
				nextRetryAt = 0
			}
		}
		return setChannelDeliveryRetry(ctx, tx, d.run, d.part, status, nextAttempts, nextRetryAt)
	})
	if saveErr != nil {
		slog.Error("save channel reply receipt", "run", d.run.ID, "error", saveErr)
	}
}

func buildFeishuSendOptions(messageID, deliveryID, text string, card bool, meta feishuDeliveryMeta, hasMeta bool) plugin.ChannelSendOptions {
	opts := plugin.ChannelSendOptions{
		MessageID:  messageID,
		DeliveryID: deliveryID,
		Text:       text,
		Card:       card,
	}
	if hasMeta {
		switch meta.ReplyTarget {
		case "topic":
			opts.MessageID = messageID
			opts.ReplyInThread = true
		case "main":
			if meta.RemoteChatID != "" {
				opts.MessageID = ""
				opts.ChatID = meta.RemoteChatID
			}
		case "dm_first":
			if meta.RemoteUserID != "" {
				opts.MessageID = ""
				opts.OpenID = meta.RemoteUserID
			}
		default: // "quote"
			opts.MessageID = messageID
		}
	}
	return opts
}

func (a *App) settleFeishuDelivery(
	runtime *channelRuntime,
	d channelDelivery,
	meta feishuDeliveryMeta,
	opts plugin.ChannelSendOptions,
	replyText string,
	live feishuStreamFinalState,
) (larkbot.DeliveryReceipt, error) {
	if d.part != "answer" || meta.ReplyStyle != "card" {
		ctx, cancel := context.WithTimeout(runtime.ctx, 12*time.Second)
		defer cancel()
		return runtime.bot.DeliverWithReceipt(ctx, opts)
	}

	now := time.Now()
	finalSpec := a.feishuBuildFinalCardSpec(runtime.botID, d.run, meta, replyText, now)
	finalCardJSON := larkbot.BuildReplyCard(finalSpec)

	// Case 1: A streaming card was already posted during execution — close streaming
	// and replace its content with the finalized card (collapsed thinking panel + answer).
	if live.messageID != "" {
		if live.withdrawn {
			return larkbot.DeliveryReceipt{}, nil
		}
		seq := live.seq
		if live.cardID != "" && !live.kitOff {
			seq = nextCardKitSeq(seq, time.Now())
			sctx, scancel := context.WithTimeout(runtime.ctx, 5*time.Second)
			if serr := runtime.bot.SetCardStreaming(sctx, live.cardID, false, finalSpec.Summary, seq); serr != nil && !larkbot.IsCardStreamClosedError(serr) {
				slog.Warn("close Feishu CardKit streaming mode failed", "bot", runtime.botID, "run", d.run.ID, "cardId", live.cardID, "error", serr)
			}
			scancel()
		}

		pctx, pcancel := context.WithTimeout(runtime.ctx, 12*time.Second)
		err := runtime.bot.PatchMessageCard(pctx, live.messageID, finalCardJSON)
		pcancel()
		if err == nil {
			return larkbot.DeliveryReceipt{
				MessageID: live.messageID,
				RootID:    live.rootID,
				ThreadID:  live.threadID,
			}, nil
		}
		if larkbot.IsMessageGoneError(err) {
			return larkbot.DeliveryReceipt{}, nil
		}
		// If PATCH was rate-limited while the CardKit entity is still active, try updating via CardKit directly.
		if larkbot.IsCardRateLimitError(err) && live.cardID != "" && !live.kitOff {
			seq = nextCardKitSeq(seq, time.Now())
			uctx, ucancel := context.WithTimeout(runtime.ctx, 10*time.Second)
			uerr := runtime.bot.UpdateCard(uctx, live.cardID, finalCardJSON, seq)
			ucancel()
			if uerr == nil {
				return larkbot.DeliveryReceipt{
					MessageID: live.messageID,
					RootID:    live.rootID,
					ThreadID:  live.threadID,
				}, nil
			}
		}
		// If the message is too old to patch or rejected permanently, post a fresh final card so the answer still lands.
		if larkbot.IsMessageUpdateExpiredError(err) || (!larkbot.IsRetryableError(err) && !errors.Is(err, plugin.ChannelDeliveryUnknown)) {
			fctx, fcancel := context.WithTimeout(runtime.ctx, 12*time.Second)
			defer fcancel()
			return runtime.bot.DeliverRawCard(fctx, opts, finalCardJSON)
		}
		return larkbot.DeliveryReceipt{}, err
	}

	// Case 2: No streaming card was opened (e.g. fast completion < 1s).
	ctx, cancel := context.WithTimeout(runtime.ctx, 12*time.Second)
	defer cancel()
	if finalSpec.ThinkingTitle != "" || feishuSummaryMention.MatchString(replyText) {
		return runtime.bot.DeliverRawCard(ctx, opts, finalCardJSON)
	}
	return runtime.bot.DeliverWithReceipt(ctx, opts)
}

func redactLocalAddresses(text string) string {
	text = localAddrRe.ReplaceAllString(text, "[local-address]")
	text = localHomePathRe.ReplaceAllString(text, "~")
	return text
}

func applyReplyMentionPolicy(text string, meta feishuDeliveryMeta) string {
	if meta.ReplyMention == "none" {
		return strings.TrimSpace(feishuAtTagRe.ReplaceAllString(text, ""))
	}
	if meta.ChatType == "group" && meta.ReplyMention == "requester" && meta.RemoteUserID != "" && meta.ReplyTarget != "dm_first" {
		if !strings.Contains(text, "<at id="+meta.RemoteUserID) && !strings.Contains(text, "user_id=\""+meta.RemoteUserID+"\"") {
			if meta.ReplyStyle == "card" {
				return "<at id=" + meta.RemoteUserID + "></at> " + text
			}
			return "<at user_id=\"" + meta.RemoteUserID + "\"></at> " + text
		}
	}
	return text
}

func feishuReplyText(d channelDelivery, meta feishuDeliveryMeta) string {
	if d.part == "request" && meta.ApprovalMode == "feishu_card" {
		return "⚠️ 当前操作需要人工确认，请在 Lever 中批准或拒绝。\nApproval required — open Lever to allow or deny."
	}
	return channelReply(d)
}

func channelReply(d channelDelivery) string {
	if d.part == "request" {
		return "此轮需要你在 Lever 确认。\nOpen Lever to respond to this turn's request."
	}
	switch d.run.Status {
	case "completed":
		// Keep retained replies (final-phase and substantive prose) across tool calls,
		// plus trailing text after the last tool/user/question.
		type replyPart struct {
			text     string
			retained bool
		}
		var parts []replyPart
		for _, item := range d.run.Items {
			switch item.Kind {
			case "text":
				if text := strings.TrimSpace(item.Text); text != "" {
					parts = append(parts, replyPart{text: text, retained: item.RetainsInCompletedRun(d.run.Continued)})
				}
			case "tool":
				kept := parts[:0]
				for _, part := range parts {
					if part.retained {
						kept = append(kept, part)
					}
				}
				parts = kept
			case "user", "question":
				parts = nil
			}
		}
		if len(parts) != 0 {
			texts := make([]string, len(parts))
			for i, part := range parts {
				texts[i] = part.text
			}
			return strings.Join(texts, "\n\n")
		}
		return "此轮已完成。打开 Lever 查看。\nFinished. Open Lever for details."
	case "unknown":
		return "此轮状态待确认。请在 Lever 查看。\nCheck this turn's status in Lever."
	case "failed":
		return "此轮执行失败。请在 Lever 查看。\nThis turn failed. Open Lever for details."
	default:
		return "此轮已停止。请在 Lever 查看。\nThis turn stopped. Open Lever for details."
	}
}

func setChannelDelivery(ctx context.Context, tx *sql.Tx, run model.Run, part, status string) error {
	if _, err := tx.ExecContext(ctx, "UPDATE channel_deliveries SET status=? WHERE run_id=? AND part=?", status, run.ID, part); err != nil {
		return err
	}
	if part != "answer" {
		return nil
	}
	return store.Event(tx, model.Event{Type: "channel-delivery", ChatID: run.ChatID, SessionID: run.SessionID})
}

func setChannelDeliveryRetry(ctx context.Context, tx *sql.Tx, run model.Run, part, status string, attempts int, nextRetryAt int64) error {
	if _, err := tx.ExecContext(ctx, "UPDATE channel_deliveries SET status=?, attempts=?, next_retry_at=? WHERE run_id=? AND part=?",
		status, attempts, nextRetryAt, run.ID, part); err != nil {
		return err
	}
	if part != "answer" {
		return nil
	}
	return store.Event(tx, model.Event{Type: "channel-delivery", ChatID: run.ChatID, SessionID: run.SessionID})
}

func (a *App) RetryChannelReply(ctx context.Context, runID string, confirmUnknown bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return conflict("The channel is no longer active")
	}
	var channel string
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT COALESCE(NULLIF(json_extract(s.data,'$.channel.channel'),''), json_extract(c.data,'$.channel'), '') FROM runs r JOIN chats c ON r.chat_id=c.id LEFT JOIN sessions s ON r.session_id=s.id WHERE r.id=?", runID).Scan(&channel); err != nil {
		return err
	}
	if channel == "" {
		// Pinned overrides route channel turns into regular Desktop chats (chats.channel == "").
		var hasFeishu bool
		if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM feishu_delivery_meta WHERE run_id=?)", runID).Scan(&hasFeishu); err == nil && hasFeishu {
			channel = larkbot.ChannelID
		} else {
			var botPlugin string
			if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT plugin_id FROM bot_channel_delivery_meta WHERE run_id=?", runID).Scan(&botPlugin); err == nil && botPlugin != "" {
				channel = botPlugin
			}
		}
	}
	var binding string
	if channel == larkbot.ChannelID {
		if !a.feishu.enabled {
			return conflict("The channel is no longer active")
		}
		var deliveryBinding string
		if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT binding_id FROM channel_deliveries WHERE run_id=? AND part='answer'", runID).Scan(&deliveryBinding); err != nil {
			return conflict("This channel reply is no longer retryable")
		}
		matched := false
		for _, bot := range a.feishu.bots {
			if bot.ID == deliveryBinding {
				matched = true
				break
			}
		}
		if !matched {
			return conflict("The channel is no longer active")
		}
		binding = deliveryBinding
	} else if p, config, err := a.personalConfig(ctx, channel); err == nil {
		if !p.Enabled || !config.Listening || config.Account == "" {
			return conflict("The channel is no longer active")
		}
		binding = personalBinding(channel, config)
	} else {
		var deliveryBinding string
		if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT binding_id FROM channel_deliveries WHERE run_id=? AND part='answer'", runID).Scan(&deliveryBinding); err != nil {
			return conflict("This channel reply is no longer retryable")
		}
		if !a.hasActiveBotChannelBinding(ctx, channel, deliveryBinding) {
			return conflict("The channel is no longer active")
		}
		binding = deliveryBinding
	}
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		run, err := store.Get[model.Run](ctx, tx, "SELECT data FROM runs WHERE id=?", runID)
		if err != nil {
			return err
		}
		query := "UPDATE channel_deliveries SET status='pending', attempts=0, next_retry_at=0 WHERE run_id=? AND binding_id=? AND part='answer' AND status='failed'"
		if confirmUnknown {
			query = "UPDATE channel_deliveries SET status='pending', attempts=0, next_retry_at=0 WHERE run_id=? AND binding_id=? AND part='answer' AND status IN ('failed','unknown')"
		}
		result, err := tx.ExecContext(ctx, query, runID, binding)
		if err != nil {
			return err
		}
		if rows, err := result.RowsAffected(); err != nil {
			return err
		} else if rows == 0 {
			return conflict("This channel reply is no longer retryable")
		}
		return store.Event(tx, model.Event{Type: "channel-delivery", ChatID: run.ChatID, SessionID: run.SessionID})
	})
}
