package app

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"lever/internal/channelcore"
	"lever/internal/model"
	"lever/internal/plugin"
	"lever/internal/store"
)

func (a *App) runBotChannelDeliveries(rt *botChannelRuntime) {
	changed, unsubscribe := a.Store.Subscribe()
	defer unsubscribe()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for rt.ctx.Err() == nil {
		a.botChannels.mu.Lock()
		stillCurrent := a.botChannels.runtimes[rt.botID] == rt
		a.botChannels.mu.Unlock()
		if !stillCurrent {
			return
		}
		delivery, err := a.claimBotChannelDelivery(rt.ctx, rt.botID)
		if err != nil && rt.ctx.Err() == nil {
			slog.Warn("claim bot channel delivery", "plugin", rt.pluginID, "bot", rt.botID, "error", err)
		}
		if delivery.run.ID != "" {
			a.deliverBotChannelReply(rt, delivery)
			continue
		}
		retryWait := a.nextChannelDeliveryDelay(rt.ctx, rt.botID)
		if retryWait > 0 && retryWait < 5*time.Second {
			timer := time.NewTimer(retryWait)
			select {
			case <-rt.ctx.Done():
				timer.Stop()
				return
			case <-changed:
				timer.Stop()
			case <-timer.C:
			}
			continue
		}
		select {
		case <-rt.ctx.Done():
			return
		case <-changed:
		case <-tick.C:
		}
	}
}

func (a *App) claimBotChannelDelivery(ctx context.Context, bindingID string) (channelDelivery, error) {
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

func (a *App) deliverBotChannelReply(rt *botChannelRuntime, d channelDelivery) {
	var meta botDeliveryMeta
	if loaded, err := store.Get[botDeliveryMeta](rt.ctx, a.Store.ReadDB(), "SELECT data FROM bot_channel_delivery_meta WHERE run_id=?", d.run.ID); err == nil {
		meta = loaded
	}

	replyText := channelReply(d)
	if meta.HideLocal {
		replyText = redactLocalAddresses(replyText)
	}

	streamMsgID, streamThreadID := "", ""
	if d.part == "answer" && rt.streams != nil {
		streamMsgID, streamThreadID = rt.streams.takeForFinal(d.run.ID)
	}
	if streamMsgID == "" && d.part == "answer" {
		streamMsgID = meta.StreamMessageID
	}
	if streamThreadID == "" && d.part == "answer" {
		streamThreadID = meta.StreamThreadID
	}
	effectiveThreadID := streamThreadID
	if effectiveThreadID == "" {
		effectiveThreadID = meta.ThreadID
	}

	maxChars := meta.MaxMessageChars
	if maxChars <= 0 {
		maxChars = rt.capabilities.MaxMessageChars
	}
	chunks := channelcore.SplitMessage(replyText, maxChars)
	if len(chunks) == 0 {
		chunks = []string{replyText}
	}

	deliveryID := d.run.ID + "-" + d.part
	if d.part == "request" && d.requestID != "" {
		deliveryID = d.requestID + "-request"
	}

	var sendErr error
	var receipt plugin.BotDeliverReceipt
	if effectiveThreadID != "" {
		receipt.ThreadID = effectiveThreadID
	}
	deliveredChunks := 0
	if d.part == "answer" && meta.DeliveredChunks > 0 && meta.DeliveredChunks < len(chunks) {
		deliveredChunks = meta.DeliveredChunks
	}
	startChunk := deliveredChunks

	// If a streaming placeholder message was already posted, finalize it with chunk 0.
	if startChunk == 0 && streamMsgID != "" && d.part == "answer" {
		if editable, ok := rt.instance.(plugin.BotEditableInstance); ok {
			if gerr := a.botChannels.gate.Acquire(rt.ctx, rt.botID); gerr != nil {
				// Retry editing the existing placeholder rather than posting a duplicate chunk 0.
				sendErr = &plugin.BotDeliverError{Err: gerr, Retryable: true, RetryAfter: 5 * time.Second}
			} else {
				ectx, cancel := context.WithTimeout(rt.ctx, 12*time.Second)
				err := editable.EditMessage(ectx, meta.RemoteChatID, streamMsgID, chunks[0])
				cancel()
				if err == nil {
					a.botChannels.gate.RecordSuccess(rt.botID)
					receipt.MessageID = streamMsgID
					receipt.ThreadID = effectiveThreadID
					startChunk = 1
					deliveredChunks = 1
				} else if retryable, _ := plugin.IsBotDeliverRetryable(err); retryable {
					a.botChannels.gate.RecordFailure(rt.botID)
					sendErr = err
				} else {
					a.botChannels.gate.ReleaseProbe(rt.botID)
					// Non-retryable edit failure (e.g. deleted placeholder): fall back to fresh Deliver.
				}
			}
		}
	}

	if sendErr == nil {
		for i := startChunk; i < len(chunks); i++ {
			if err := a.botChannels.gate.Acquire(rt.ctx, rt.botID); err != nil {
				sendErr = &plugin.BotDeliverError{Err: err, Retryable: true, RetryAfter: 5 * time.Second}
				break
			}
			req := plugin.BotDeliverRequest{
				ChatID:        meta.RemoteChatID,
				UserID:        meta.RemoteUserID,
				MessageID:     d.messageID,
				ThreadID:      receipt.ThreadID,
				DeliveryID:    deliveryID,
				Text:          chunks[i],
				ReplyInThread: meta.ReplyTarget == "topic",
				QuoteReply:    meta.ReplyTarget == "quote",
				Markdown:      true,
			}
			if i > 0 {
				req.DeliveryID = deliveryID + "-part-" + strconv.Itoa(i)
			}
			dctx, cancel := context.WithTimeout(rt.ctx, 15*time.Second)
			rec, err := rt.instance.Deliver(dctx, req)
			cancel()
			if err != nil {
				if retryable, _ := plugin.IsBotDeliverRetryable(err); retryable {
					a.botChannels.gate.RecordFailure(rt.botID)
				} else {
					a.botChannels.gate.ReleaseProbe(rt.botID)
				}
				sendErr = err
				break
			}
			a.botChannels.gate.RecordSuccess(rt.botID)
			deliveredChunks = i + 1
			if receipt.MessageID == "" {
				receipt.MessageID = rec.MessageID
			}
			if receipt.ThreadID == "" && rec.ThreadID != "" {
				receipt.ThreadID = rec.ThreadID
			}
		}
	}

	// Best-effort reaction swap on completion when declared in capabilities.
	if sendErr == nil && d.part == "answer" && rt.capabilities.Reactions && meta.ReactionDone != "" && meta.ReactionDone != meta.Reaction {
		if reactInst, ok := rt.instance.(plugin.BotReactionInstance); ok {
			rctx, cancel := context.WithTimeout(rt.ctx, 6*time.Second)
			if meta.Reaction != "" {
				_ = reactInst.RemoveReaction(rctx, meta.RemoteChatID, d.messageID, meta.Reaction)
			}
			_ = reactInst.AddReaction(rctx, meta.RemoteChatID, d.messageID, meta.ReactionDone)
			cancel()
		}
	}

	status := "sent"
	nextAttempts := d.attempts
	nextRetryAt := int64(0)
	if sendErr != nil {
		if plugin.IsBotDeliverUnknown(sendErr) {
			status = "unknown"
		} else if retryable, retryAfter := plugin.IsBotDeliverRetryable(sendErr); retryable {
			if retryAfter > 5*time.Minute {
				retryAfter = 5 * time.Minute
			}
			if delay, ok := channelRetryDelay(d.attempts); ok {
				if retryAfter > delay {
					delay = retryAfter
				}
				status = "pending"
				nextAttempts = d.attempts + 1
				nextRetryAt = time.Now().Add(delay).UnixMilli()
			} else {
				status = "failed"
			}
		} else {
			status = "failed"
		}
	}

	wctx, wcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer wcancel()
	_ = a.Store.Write(wctx, func(tx *sql.Tx) error {
		if d.part == "answer" && deliveredChunks > meta.DeliveredChunks {
			_, _ = tx.ExecContext(wctx,
				"UPDATE bot_channel_delivery_meta SET data=json_set(data,'$.deliveredChunks',?,'$.streamThreadId',?) WHERE run_id=?",
				deliveredChunks, receipt.ThreadID, d.run.ID)
		}
		if sendErr == nil && d.part == "answer" && receipt.ThreadID != "" && d.run.ChatID != "" && d.run.SessionID != "" && meta.RemoteChatID != "" {
			var sessionExists bool
			if serr := tx.QueryRowContext(wctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE id=? AND chat_id=?)", d.run.SessionID, d.run.ChatID).Scan(&sessionExists); serr == nil && sessionExists {
				_ = upsertBotChannelRoute(wctx, tx, rt.pluginID, rt.botID, "session", meta.RemoteChatID+":"+receipt.ThreadID, d.run.ChatID, d.run.SessionID, now())
			}
		}
		if status == "failed" || status == "pending" {
			var stillSending bool
			if err := tx.QueryRowContext(wctx, "SELECT EXISTS(SELECT 1 FROM channel_deliveries WHERE run_id=? AND part=? AND binding_id=? AND status='sending')",
				d.run.ID, d.part, rt.botID).Scan(&stillSending); err != nil {
				return err
			}
			if !stillSending {
				return nil
			}
		}
		return setChannelDeliveryRetry(wctx, tx, d.run, d.part, status, nextAttempts, nextRetryAt)
	})
}
