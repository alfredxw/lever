package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"lever/internal/model"
	"lever/internal/plugin"
)

const (
	botStreamInitialDelay = 1200 * time.Millisecond
	botStreamMinUpdate    = 1400 * time.Millisecond
)

type botStreamManager struct {
	mu      sync.Mutex
	active  map[string]*botRunStream
	settled map[string]time.Time
}

type botRunStream struct {
	mu            sync.Mutex
	runID         string
	originMsgID   string
	meta          botDeliveryMeta
	messageID     string
	threadID      string
	lastRendered  string
	lastUpdatedAt time.Time
	quietUntil    time.Time
	settled       bool
}

func newBotStreamManager() *botStreamManager {
	return &botStreamManager{
		active:  make(map[string]*botRunStream),
		settled: make(map[string]time.Time),
	}
}

func (m *botStreamManager) hasTracked(runID string) bool {
	if m == nil || runID == "" {
		return false
	}
	m.mu.Lock()
	_, ok := m.active[runID]
	m.mu.Unlock()
	return ok
}

func (m *botStreamManager) getOrAttach(runID, originMsgID string, meta botDeliveryMeta) *botRunStream {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, done := m.settled[runID]; done {
		return nil
	}
	if s, ok := m.active[runID]; ok {
		return s
	}
	s := &botRunStream{
		runID:       runID,
		originMsgID: originMsgID,
		meta:        meta,
		messageID:   meta.StreamMessageID,
		threadID:    meta.StreamThreadID,
	}
	m.active[runID] = s
	return s
}

func (m *botStreamManager) takeForFinal(runID string) (string, string) {
	if m == nil {
		return "", ""
	}
	m.mu.Lock()
	m.settled[runID] = time.Now()
	s, ok := m.active[runID]
	if ok {
		delete(m.active, runID)
	}
	m.mu.Unlock()
	if !ok || s == nil {
		return "", ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settled = true
	return s.messageID, s.threadID
}

func (m *botStreamManager) cancelDM() {
	if m == nil {
		return
	}
	m.mu.Lock()
	var victims []*botRunStream
	for runID, s := range m.active {
		if s.meta.ChatType == "dm" {
			delete(m.active, runID)
			m.settled[runID] = time.Now()
			victims = append(victims, s)
		}
	}
	m.mu.Unlock()
	for _, s := range victims {
		s.mu.Lock()
		s.settled = true
		s.mu.Unlock()
	}
}

func (m *botStreamManager) prune(keep map[string]bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, s := range m.active {
		if keep[id] {
			continue
		}
		if s.mu.TryLock() {
			if s.settled || s.messageID == "" {
				delete(m.active, id)
			}
			s.mu.Unlock()
		}
	}
	cutoff := time.Now().Add(-5 * time.Minute)
	for id, at := range m.settled {
		if at.Before(cutoff) {
			delete(m.settled, id)
		}
	}
}

func (a *App) runBotChannelStreams(rt *botChannelRuntime) {
	if rt == nil || rt.instance == nil || rt.streams == nil || !rt.capabilities.EditMessage {
		return
	}
	editable, ok := rt.instance.(plugin.BotEditableInstance)
	if !ok {
		return
	}
	changed, unsubStore := a.Store.Subscribe()
	defer unsubStore()
	liveCh, unsubLive := a.Store.LiveText.Subscribe("")
	defer unsubLive()

	tick := time.NewTicker(800 * time.Millisecond)
	defer tick.Stop()

	for rt.ctx.Err() == nil {
		a.botChannels.mu.Lock()
		stillCurrent := a.botChannels.runtimes[rt.botID] == rt
		a.botChannels.mu.Unlock()
		if !stillCurrent {
			return
		}
		a.pollBotChannelStreams(rt, editable)

	waitLoop:
		for {
			select {
			case <-rt.ctx.Done():
				return
			case <-changed:
				break waitLoop
			case ev := <-liveCh:
				if rt.streams.hasTracked(ev.RunID) {
					break waitLoop
				}
			case <-tick.C:
				break waitLoop
			}
		}
	}
}

func (a *App) pollBotChannelStreams(rt *botChannelRuntime, editable plugin.BotEditableInstance) {
	type activeBotStreamRow struct {
		runID       string
		originMsgID string
		run         model.Run
		meta        botDeliveryMeta
	}
	rows, err := a.Store.ReadDB().QueryContext(rt.ctx, `
SELECT d.run_id, d.message_id, r.data, m.data
FROM channel_deliveries d
JOIN runs r ON r.id=d.run_id
JOIN bot_channel_delivery_meta m ON m.run_id=d.run_id
WHERE d.binding_id=? AND d.part='answer' AND d.status='pending'
  AND r.status IN ('running','waiting_user')
  AND coalesce(json_extract(m.data,'$.streaming'),0)=1
ORDER BY r.sequence ASC`, rt.botID)
	if err != nil {
		return
	}
	var active []activeBotStreamRow
	for rows.Next() {
		var runID, originMsgID, rawRun, rawMeta string
		if err := rows.Scan(&runID, &originMsgID, &rawRun, &rawMeta); err != nil {
			continue
		}
		var run model.Run
		var meta botDeliveryMeta
		if json.Unmarshal([]byte(rawRun), &run) != nil || json.Unmarshal([]byte(rawMeta), &meta) != nil {
			continue
		}
		active = append(active, activeBotStreamRow{
			runID:       runID,
			originMsgID: originMsgID,
			run:         run,
			meta:        meta,
		})
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		return
	}
	keep := make(map[string]bool, len(active))
	for _, row := range active {
		run := row.run
		a.Store.LiveText.Overlay(&run)
		keep[row.runID] = true
		s := rt.streams.getOrAttach(row.runID, row.originMsgID, row.meta)
		if s == nil {
			continue
		}
		a.tickBotRunStream(rt, editable, s, run, row.meta)
	}
	rt.streams.prune(keep)
}

func renderBotLiveSnapshot(run model.Run, meta botDeliveryMeta, nowTime time.Time) string {
	var answerParts []string
	toolCount := 0
	for _, item := range run.Items {
		switch item.Kind {
		case "text":
			if t := strings.TrimSpace(item.Text); t != "" {
				answerParts = append(answerParts, t)
			}
		case "tool":
			toolCount++
		}
	}
	elapsed := time.Duration(0)
	if started := parseFeishuRFC3339(run.StartedAt); !started.IsZero() {
		elapsed = nowTime.Sub(started).Truncate(time.Second)
	}
	if len(answerParts) > 0 {
		text := strings.Join(answerParts, "\n\n")
		if meta.HideLocal {
			text = redactLocalAddresses(text)
		}
		limit := meta.MaxMessageChars
		if limit <= 0 {
			limit = 3500
		}
		if limit < 64 {
			limit = 64
		}
		if runes := []rune(text); len(runes) > limit-16 {
			text = string(runes[:limit-16]) + "…"
		}
		return text
	}
	// Clean single-line progress indicator for non-card platforms while thinking/running tools.
	secs := int(elapsed.Seconds())
	if toolCount > 0 {
		return fmt.Sprintf("思考中 · %ds · %d 次工具调用…", secs, toolCount)
	}
	return fmt.Sprintf("思考中 · %ds…", secs)
}

func (a *App) tickBotRunStream(rt *botChannelRuntime, editable plugin.BotEditableInstance, s *botRunStream, run model.Run, meta botDeliveryMeta) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled || rt.ctx.Err() != nil {
		return
	}
	nowTime := time.Now()
	if nowTime.Before(s.quietUntil) {
		return
	}
	if started := parseFeishuRFC3339(run.StartedAt); !started.IsZero() && nowTime.Sub(started) < botStreamInitialDelay && s.messageID == "" {
		return
	}
	rendered := renderBotLiveSnapshot(run, meta, nowTime)
	if strings.TrimSpace(rendered) == "" {
		return
	}
	if s.messageID == "" {
		if err := a.botChannels.gate.Acquire(rt.ctx, rt.botID); err != nil {
			s.quietUntil = nowTime.Add(3 * time.Second)
			return
		}
		dctx, cancel := context.WithTimeout(rt.ctx, 10*time.Second)
		rec, err := rt.instance.Deliver(dctx, plugin.BotDeliverRequest{
			ChatID:        meta.RemoteChatID,
			MessageID:     s.originMsgID,
			ThreadID:      meta.ThreadID,
			DeliveryID:    run.ID + "-stream-open",
			Text:          rendered,
			ReplyInThread: meta.ReplyTarget == "topic",
			QuoteReply:    meta.ReplyTarget == "quote",
			Markdown:      true,
		})
		cancel()
		if err != nil {
			if retryable, retryAfter := plugin.IsBotDeliverRetryable(err); retryable {
				a.botChannels.gate.RecordFailure(rt.botID)
				if retryAfter > 5*time.Second {
					s.quietUntil = nowTime.Add(retryAfter)
					return
				}
			} else {
				a.botChannels.gate.ReleaseProbe(rt.botID)
			}
			s.quietUntil = nowTime.Add(5 * time.Second)
			return
		}
		a.botChannels.gate.RecordSuccess(rt.botID)
		s.messageID = rec.MessageID
		s.threadID = rec.ThreadID
		s.lastRendered = rendered
		s.lastUpdatedAt = nowTime
		if rec.MessageID != "" {
			_ = a.Store.Write(rt.ctx, func(tx *sql.Tx) error {
				_, err := tx.ExecContext(rt.ctx,
					"UPDATE bot_channel_delivery_meta SET data=json_set(data,'$.streamMessageId',?,'$.streamThreadId',?) WHERE run_id=?",
					rec.MessageID, rec.ThreadID, run.ID)
				return err
			})
		}
		return
	}

	if rendered == s.lastRendered {
		return
	}
	if nowTime.Sub(s.lastUpdatedAt) < botStreamMinUpdate {
		return
	}
	if utf8.RuneCountInString(rendered) == 0 {
		return
	}
	if err := a.botChannels.gate.Acquire(rt.ctx, rt.botID); err != nil {
		s.quietUntil = nowTime.Add(3 * time.Second)
		return
	}
	ectx, cancel := context.WithTimeout(rt.ctx, 10*time.Second)
	err := editable.EditMessage(ectx, meta.RemoteChatID, s.messageID, rendered)
	cancel()
	if err != nil {
		backoff := 5 * time.Second
		if retryable, retryAfter := plugin.IsBotDeliverRetryable(err); retryable {
			a.botChannels.gate.RecordFailure(rt.botID)
			if retryAfter > backoff {
				backoff = retryAfter
			}
		} else {
			a.botChannels.gate.ReleaseProbe(rt.botID)
		}
		s.quietUntil = nowTime.Add(backoff)
		return
	}
	a.botChannels.gate.RecordSuccess(rt.botID)
	s.lastRendered = rendered
	s.lastUpdatedAt = nowTime
}
