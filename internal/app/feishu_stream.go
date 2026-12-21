package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"lever/internal/model"
	larkbot "lever/internal/plugin/builtin/lark-bot"
)

const (
	feishuCardKitDownFor     = 10 * time.Minute
	feishuCardKitCheckEvery  = 30 * time.Second
	feishuPatchBackoffFirst  = 5 * time.Second
	feishuPatchBackoffMax    = 30 * time.Second
	feishuCardKitScope       = "cardkit:card:write"
	feishuStreamSummaryRunes = 60
	feishuStreamOrphanGrace  = 2 * time.Minute
)

var (
	feishuCardKitEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	feishuStreamTimingMu     sync.RWMutex
	feishuStreamInitialDelay = 1 * time.Second
	feishuStreamMinUpdate    = 900 * time.Millisecond
	feishuStreamPatchUpdate  = 1800 * time.Millisecond
	feishuStreamIdleUpdate   = 3 * time.Second
	feishuStreamTickInterval = 500 * time.Millisecond
)

// SetFeishuStreamTimings overrides Feishu streaming card timing knobs (intended for tests)
// and returns a restore function.
func SetFeishuStreamTimings(initialDelay, minUpdate, idleUpdate time.Duration) func() {
	feishuStreamTimingMu.Lock()
	prevInit := feishuStreamInitialDelay
	prevMin := feishuStreamMinUpdate
	prevPatch := feishuStreamPatchUpdate
	prevIdle := feishuStreamIdleUpdate
	prevTick := feishuStreamTickInterval
	feishuStreamInitialDelay = initialDelay
	feishuStreamMinUpdate = minUpdate
	feishuStreamPatchUpdate = minUpdate
	feishuStreamIdleUpdate = idleUpdate
	if minUpdate > 0 && minUpdate < prevTick {
		feishuStreamTickInterval = minUpdate
	}
	feishuStreamTimingMu.Unlock()
	return func() {
		feishuStreamTimingMu.Lock()
		feishuStreamInitialDelay = prevInit
		feishuStreamMinUpdate = prevMin
		feishuStreamPatchUpdate = prevPatch
		feishuStreamIdleUpdate = prevIdle
		feishuStreamTickInterval = prevTick
		feishuStreamTimingMu.Unlock()
	}
}

func currentFeishuStreamTimings() (initialDelay, minUpdate, patchUpdate, idleUpdate, tick time.Duration) {
	feishuStreamTimingMu.RLock()
	defer feishuStreamTimingMu.RUnlock()
	return feishuStreamInitialDelay, feishuStreamMinUpdate, feishuStreamPatchUpdate, feishuStreamIdleUpdate, feishuStreamTickInterval
}

func nextCardKitSeq(prev int64, now time.Time) int64 {
	n := int64(now.Sub(feishuCardKitEpoch) / (100 * time.Millisecond))
	if n <= prev {
		n = prev + 1
	}
	if n < 1 {
		n = 1
	}
	return n
}

// feishuStreamManager coordinates in-flight streaming cards for one Feishu bot runtime.
type feishuStreamManager struct {
	mu           sync.Mutex
	active       map[string]*feishuRunStream
	settledIDs   map[string]time.Time
	kitDownUntil time.Time
}

func newFeishuStreamManager() *feishuStreamManager {
	return &feishuStreamManager{
		active:     make(map[string]*feishuRunStream),
		settledIDs: make(map[string]time.Time),
	}
}

type feishuStreamFinalState struct {
	cardID    string
	messageID string
	rootID    string
	threadID  string
	seq       int64
	kitOff    bool
	withdrawn bool
}

type feishuRunStream struct {
	mu             sync.Mutex
	runID          string
	originMsgID    string
	meta           feishuDeliveryMeta
	cardID         string
	messageID      string
	rootID         string
	threadID       string
	seq            int64
	shape          [32]byte
	contentKey     string
	streamedAnswer string
	lastCardJSON   string
	lastUpdatedAt  time.Time
	lastCheckedAt  time.Time
	inactiveSince  time.Time
	backoff        time.Duration
	quietUntil     time.Time
	kitOff         bool
	withdrawn      bool
	settled        bool
}

func (s *feishuRunStream) nextSeq(now time.Time) int64 {
	s.seq = nextCardKitSeq(s.seq, now)
	return s.seq
}

func (m *feishuStreamManager) kitIsDown(now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return now.Before(m.kitDownUntil)
}

func (m *feishuStreamManager) markKitDown(now time.Time) {
	m.mu.Lock()
	m.kitDownUntil = now.Add(feishuCardKitDownFor)
	m.mu.Unlock()
}

func (m *feishuStreamManager) getOrAttach(runID, originMsgID string, meta feishuDeliveryMeta) *feishuRunStream {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, settled := m.settledIDs[runID]; settled {
		return nil
	}
	if s, ok := m.active[runID]; ok {
		return s
	}
	s := &feishuRunStream{
		runID:       runID,
		originMsgID: originMsgID,
		meta:        meta,
		cardID:      meta.StreamCardID,
		messageID:   meta.StreamMessageID,
		rootID:      meta.StreamRootID,
		threadID:    meta.StreamThreadID,
	}
	m.active[runID] = s
	return s
}

func (m *feishuStreamManager) hasTrackedRun(runID string) bool {
	if m == nil || runID == "" {
		return false
	}
	m.mu.Lock()
	_, ok := m.active[runID]
	m.mu.Unlock()
	return ok
}

func (m *feishuStreamManager) trackedRunIDs() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]bool, len(m.active))
	for id := range m.active {
		out[id] = true
	}
	return out
}

func (m *feishuStreamManager) pruneExcept(keep map[string]bool) {
	m.pruneExceptAt(keep, time.Now(), feishuStreamOrphanGrace)
}

func (m *feishuStreamManager) pruneExceptAt(keep map[string]bool, nowTime time.Time, orphanGrace time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, s := range m.active {
		if keep[id] {
			if s.mu.TryLock() {
				s.inactiveSince = time.Time{}
				s.mu.Unlock()
			}
			continue
		}
		if s.mu.TryLock() {
			if s.settled || s.messageID == "" {
				delete(m.active, id)
			} else if s.inactiveSince.IsZero() {
				s.inactiveSince = nowTime
			} else if nowTime.Sub(s.inactiveSince) >= orphanGrace {
				delete(m.active, id)
			}
			s.mu.Unlock()
		}
	}
	if len(m.settledIDs) > 0 {
		cutoff := nowTime.Add(-5 * time.Minute)
		for id, at := range m.settledIDs {
			if at.Before(cutoff) {
				delete(m.settledIDs, id)
			}
		}
	}
}

func (m *feishuStreamManager) cancelRuns(runIDs []string) {
	if m == nil || len(runIDs) == 0 {
		return
	}
	nowTime := time.Now()
	m.mu.Lock()
	var dropped []*feishuRunStream
	for _, id := range runIDs {
		if id == "" {
			continue
		}
		m.settledIDs[id] = nowTime
		if s, ok := m.active[id]; ok {
			delete(m.active, id)
			dropped = append(dropped, s)
		}
	}
	m.mu.Unlock()
	for _, s := range dropped {
		s.mu.Lock()
		s.settled = true
		s.mu.Unlock()
	}
}

func (m *feishuStreamManager) cancelRemoteChat(remoteChatID string) {
	if m == nil || remoteChatID == "" {
		return
	}
	nowTime := time.Now()
	m.mu.Lock()
	var dropped []*feishuRunStream
	for id, s := range m.active {
		if s != nil && s.meta.RemoteChatID == remoteChatID {
			m.settledIDs[id] = nowTime
			delete(m.active, id)
			dropped = append(dropped, s)
		}
	}
	m.mu.Unlock()
	for _, s := range dropped {
		s.mu.Lock()
		s.settled = true
		s.mu.Unlock()
	}
}

// takeForFinal locks and detaches the run's live stream state so final settlement
// owns the card exclusively without racing against an in-flight streaming write.
func (m *feishuStreamManager) takeForFinal(runID string) (feishuStreamFinalState, bool) {
	if m == nil {
		return feishuStreamFinalState{}, false
	}
	m.mu.Lock()
	m.settledIDs[runID] = time.Now()
	s, ok := m.active[runID]
	if ok {
		delete(m.active, runID)
	}
	m.mu.Unlock()
	if !ok || s == nil {
		return feishuStreamFinalState{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settled = true
	return feishuStreamFinalState{
		cardID:    s.cardID,
		messageID: s.messageID,
		rootID:    s.rootID,
		threadID:  s.threadID,
		seq:       s.seq,
		kitOff:    s.kitOff,
		withdrawn: s.withdrawn,
	}, true
}

func (a *App) runFeishuStreams(runtime *channelRuntime) {
	if runtime == nil || runtime.bot == nil || runtime.streams == nil {
		return
	}
	changed, unsubStore := a.Store.Subscribe()
	defer unsubStore()
	liveCh, unsubLive := a.Store.LiveText.Subscribe("")
	defer unsubLive()

	_, _, _, _, tickInterval := currentFeishuStreamTimings()
	if tickInterval < 20*time.Millisecond {
		tickInterval = 20 * time.Millisecond
	}
	tick := time.NewTicker(tickInterval)
	defer tick.Stop()

	for runtime.ctx.Err() == nil {
		a.mu.Lock()
		stillCurrent := a.feishu.runtimes[runtime.botID] == runtime
		bindingID := ""
		if _, cfg := a.findFeishuBotLocked(runtime.botID); cfg != nil {
			bindingID = cfg.ID
		}
		a.mu.Unlock()
		if !stillCurrent {
			return
		}
		if bindingID != "" {
			a.pollFeishuStreams(runtime, bindingID)
		}

	waitLoop:
		for {
			select {
			case <-runtime.ctx.Done():
				return
			case <-changed:
				break waitLoop
			case ev := <-liveCh:
				// Wake promptly only when a tracked Feishu run emits live text/reasoning/tool progress.
				// Ignore unrelated local-chat streaming frames so we do not lock App.mu or query SQLite at 20Hz.
				if runtime.streams.hasTrackedRun(ev.RunID) {
					break waitLoop
				}
			case <-tick.C:
				break waitLoop
			}
		}
	}
}

type activeFeishuStreamRow struct {
	runID     string
	messageID string
	run       model.Run
	meta      feishuDeliveryMeta
}

func (a *App) loadActiveFeishuStreamRows(ctx context.Context, bindingID string) []activeFeishuStreamRow {
	rows, err := a.Store.ReadDB().QueryContext(ctx, `
SELECT d.run_id, d.message_id, r.data, m.data
FROM channel_deliveries d
JOIN runs r ON r.id=d.run_id
JOIN feishu_delivery_meta m ON m.run_id=d.run_id
WHERE d.binding_id=? AND d.part='answer' AND d.status='pending'
  AND r.status IN ('running','waiting_user')
  AND coalesce(json_extract(m.data,'$.replyStyle'),'')='card'
ORDER BY r.sequence ASC`, bindingID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []activeFeishuStreamRow
	for rows.Next() {
		var row activeFeishuStreamRow
		var rawRun, rawMeta string
		if err := rows.Scan(&row.runID, &row.messageID, &rawRun, &rawMeta); err != nil {
			continue
		}
		if err := json.Unmarshal([]byte(rawRun), &row.run); err != nil {
			continue
		}
		if err := json.Unmarshal([]byte(rawMeta), &row.meta); err != nil {
			continue
		}
		a.Store.LiveText.Overlay(&row.run)
		out = append(out, row)
	}
	return out
}

func (a *App) pollFeishuStreams(runtime *channelRuntime, bindingID string) {
	activeRows := a.loadActiveFeishuStreamRows(runtime.ctx, bindingID)
	keep := make(map[string]bool, len(activeRows))
	for _, row := range activeRows {
		keep[row.runID] = true
		s := runtime.streams.getOrAttach(row.runID, row.messageID, row.meta)
		if s == nil {
			continue
		}
		a.tickFeishuRunStream(runtime, s, row.run, row.meta)
	}
	runtime.streams.pruneExcept(keep)
}

func (a *App) tickFeishuRunStream(runtime *channelRuntime, s *feishuRunStream, run model.Run, meta feishuDeliveryMeta) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled || s.withdrawn || runtime.ctx.Err() != nil {
		return
	}

	now := time.Now()
	initialDelay, minUpdate, patchUpdate, idleUpdate, _ := currentFeishuStreamTimings()
	elapsed := feishuRunElapsed(run, now)
	spec := a.feishuBuildLiveCardSpec(runtime.botID, run, meta, now)

	// Gate initial card creation to avoid empty flicker on quick turns.
	if s.messageID == "" {
		if elapsed < initialDelay {
			return
		}
		// When thinking is disabled, wait until actual answer text starts arriving.
		if !meta.ShowThinking && strings.TrimSpace(spec.Answer) == "" {
			return
		}
		a.openFeishuStreamCard(runtime, s, run, meta, spec, now)
		return
	}

	// Periodically verify CardKit entity's message was not withdrawn/deleted.
	if s.cardID != "" && !s.kitOff && now.Sub(s.lastCheckedAt) >= feishuCardKitCheckEvery {
		s.lastCheckedAt = now
		cctx, cancel := context.WithTimeout(runtime.ctx, 5*time.Second)
		detail, err := runtime.bot.GetMessage(cctx, s.messageID)
		cancel()
		if larkbot.IsMessageGoneError(err) || (err == nil && detail.MessageID == s.messageID && detail.Deleted) {
			s.withdrawn = true
			return
		}
	}

	// Respect rate-limit backoff window on PATCH fallback.
	if now.Before(s.quietUntil) {
		return
	}

	useKit := s.cardID != "" && !s.kitOff
	cadence := minUpdate
	if !useKit {
		cadence = patchUpdate
	}

	shape := larkbot.ReplyCardShapeHash(spec)
	contentKey := feishuLiveContentKey(run, spec)
	contentChanged := contentKey != s.contentKey
	cardJSON := larkbot.BuildReplyCard(spec)

	if cardJSON == s.lastCardJSON {
		return
	}
	since := now.Sub(s.lastUpdatedAt)
	// When only the elapsed timer moved (no new answer/reasoning/tools/status),
	// refresh at idleUpdate (3s) so quiet long runs don't waste API calls.
	if !contentChanged && since < idleUpdate {
		return
	}
	if since < cadence {
		return
	}

	if useKit {
		if err := a.updateFeishuCardKit(runtime, s, spec, shape, now); err == nil {
			s.lastCardJSON = cardJSON
			s.contentKey = contentKey
			s.lastUpdatedAt = now
			return
		} else {
			slog.Warn("Feishu CardKit live update failed; falling back to message patch", "bot", runtime.botID, "run", s.runID, "cardId", s.cardID, "error", err)
			s.kitOff = true
		}
	}

	// Fallback: throttled in-place PATCH on the interactive message.
	patchSpec := spec
	patchSpec.Streaming = false
	patchJSON := larkbot.BuildReplyCard(patchSpec)
	if patchJSON == s.lastCardJSON {
		return
	}
	pctx, cancel := context.WithTimeout(runtime.ctx, 8*time.Second)
	err := runtime.bot.PatchMessageCard(pctx, s.messageID, patchJSON)
	cancel()
	switch {
	case err == nil:
		s.lastCardJSON = patchJSON
		s.contentKey = contentKey
		s.streamedAnswer = spec.Answer
		s.shape = shape
		s.lastUpdatedAt = now
		s.backoff = 0
	case larkbot.IsMessageGoneError(err):
		s.withdrawn = true
	case larkbot.IsCardRateLimitError(err):
		if s.backoff == 0 {
			s.backoff = feishuPatchBackoffFirst
		} else {
			s.backoff = min(s.backoff*2, feishuPatchBackoffMax)
		}
		s.quietUntil = now.Add(s.backoff)
		slog.Warn("Feishu card patch rate-limited", "bot", runtime.botID, "run", s.runID, "backoff", s.backoff, "error", err)
	default:
		slog.Warn("Feishu card patch failed", "bot", runtime.botID, "run", s.runID, "error", err)
	}
}

func (a *App) openFeishuStreamCard(runtime *channelRuntime, s *feishuRunStream, run model.Run, meta feishuDeliveryMeta, spec larkbot.ReplyCardSpec, now time.Time) {
	opts := buildFeishuSendOptions(s.originMsgID, s.runID+"-stream", "", true, meta, true)
	cardJSON := larkbot.BuildReplyCard(spec)

	var (
		cardID  string
		receipt larkbot.DeliveryReceipt
		err     error
	)

	if !runtime.streams.kitIsDown(now) {
		cctx, cancel := context.WithTimeout(runtime.ctx, 8*time.Second)
		cardID, err = runtime.bot.CreateCard(cctx, cardJSON)
		cancel()
		if err == nil && cardID != "" {
			a.clearFeishuMissingScope(runtime.botID, feishuCardKitScope)
			dctx, dcancel := context.WithTimeout(runtime.ctx, 10*time.Second)
			receipt, err = runtime.bot.DeliverCardEntity(dctx, opts, cardID)
			dcancel()
			if err != nil {
				slog.Warn("deliver Feishu CardKit entity failed", "bot", runtime.botID, "run", s.runID, "error", err)
				return
			}
		} else {
			if larkbot.IsScopeError(err) {
				a.recordFeishuMissingScope(runtime.botID, feishuCardKitScope)
			}
			slog.Warn("create Feishu CardKit entity failed; falling back to message patch", "bot", runtime.botID, "run", s.runID, "error", err)
			runtime.streams.markKitDown(now)
			cardID = ""
		}
	}

	if cardID == "" {
		patchSpec := spec
		patchSpec.Streaming = false
		cardJSON = larkbot.BuildReplyCard(patchSpec)
		dctx, dcancel := context.WithTimeout(runtime.ctx, 10*time.Second)
		receipt, err = runtime.bot.DeliverRawCard(dctx, opts, cardJSON)
		dcancel()
		if err != nil {
			slog.Warn("deliver Feishu fallback streaming card failed", "bot", runtime.botID, "run", s.runID, "error", err)
			return
		}
		s.kitOff = true
	}

	s.cardID = cardID
	s.messageID = receipt.MessageID
	s.rootID = receipt.RootID
	s.threadID = receipt.ThreadID
	s.shape = larkbot.ReplyCardShapeHash(spec)
	s.contentKey = feishuLiveContentKey(run, spec)
	s.streamedAnswer = spec.Answer
	s.lastCardJSON = cardJSON
	s.lastUpdatedAt = now
	s.lastCheckedAt = now

	// Persist stream card identifiers so final settlement (even across restart) updates this exact card.
	pctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer cancel()
	_ = a.Store.Write(pctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(pctx, `UPDATE feishu_delivery_meta
SET data=json_set(data,
  '$.streamCardId', ?,
  '$.streamMessageId', ?,
  '$.streamRootId', ?,
  '$.streamThreadId', ?)
WHERE run_id=?`, cardID, receipt.MessageID, receipt.RootID, receipt.ThreadID, s.runID); err != nil {
			return err
		}
		if shouldTrackFeishuReceiptRoot(meta) &&
			receipt.RootID != "" && run.ChatID != "" && run.SessionID != "" {
			var sessionExists bool
			if serr := tx.QueryRowContext(pctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE id=? AND chat_id=?)", run.SessionID, run.ChatID).Scan(&sessionExists); serr == nil && sessionExists {
				_ = upsertFeishuRoute(pctx, tx, runtime.botID, "session", meta.RemoteChatID+":"+receipt.RootID, run.ChatID, run.SessionID, now.UTC().Format(time.RFC3339))
			}
		}
		return nil
	})
}

func (a *App) updateFeishuCardKit(runtime *channelRuntime, s *feishuRunStream, spec larkbot.ReplyCardSpec, shape [32]byte, now time.Time) error {
	writeWithRenew := func(fn func(ctx context.Context, seq int64) error) error {
		cctx, cancel := context.WithTimeout(runtime.ctx, 8*time.Second)
		err := fn(cctx, s.nextSeq(now))
		cancel()
		if !larkbot.IsCardStreamClosedError(err) {
			return err
		}
		// CardKit auto-closes streaming after 10 minutes (300309): re-enable and retry once.
		rctx, rcancel := context.WithTimeout(runtime.ctx, 8*time.Second)
		serr := runtime.bot.SetCardStreaming(rctx, s.cardID, true, spec.Summary, s.nextSeq(time.Now()))
		rcancel()
		if serr != nil {
			return serr
		}
		retryCtx, retryCancel := context.WithTimeout(runtime.ctx, 8*time.Second)
		defer retryCancel()
		return fn(retryCtx, s.nextSeq(time.Now()))
	}

	answer := spec.Answer
	clearing := answer == "" && s.streamedAnswer != ""
	replaced := answer != "" && s.streamedAnswer != "" && !strings.HasPrefix(answer, s.streamedAnswer)

	if shape != s.shape || clearing || replaced {
		updateSpec := spec
		if !clearing && !replaced {
			// Preserve already-streamed answer prefix on whole-card update; stream new suffix below.
			updateSpec.Answer = s.streamedAnswer
		}
		updateJSON := larkbot.BuildReplyCard(updateSpec)
		if err := writeWithRenew(func(ctx context.Context, seq int64) error {
			return runtime.bot.UpdateCard(ctx, s.cardID, updateJSON, seq)
		}); err != nil {
			return err
		}
		s.shape = shape
		if clearing {
			s.streamedAnswer = ""
		} else if replaced {
			s.streamedAnswer = answer
		}
	}

	if answer != "" && answer != s.streamedAnswer {
		if err := writeWithRenew(func(ctx context.Context, seq int64) error {
			return runtime.bot.StreamCardElement(ctx, s.cardID, larkbot.CardAnswerElementID, answer, seq)
		}); err != nil {
			return err
		}
		s.streamedAnswer = answer
	}
	return nil
}

// feishuLiveContentKey captures everything substantive about the live card except
// the ticking elapsed duration string, so idle clock ticks stay throttled at idleUpdate.
func feishuLiveContentKey(run model.Run, spec larkbot.ReplyCardSpec) string {
	var b strings.Builder
	b.WriteString(run.Status)
	b.WriteByte(0)
	if spec.ThinkingExpanded {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	b.WriteByte(0)
	b.WriteString(spec.Answer)
	for _, entry := range spec.ThinkingEntries {
		b.WriteByte(0)
		b.WriteString(entry)
	}
	return b.String()
}

func feishuRunElapsed(run model.Run, now time.Time) time.Duration {
	start := parseFeishuRunTime(run.StartedAt)
	if start.IsZero() {
		start = parseFeishuRunTime(run.CreatedAt)
	}
	if start.IsZero() {
		return 0
	}
	end := now
	if run.Status != "running" && run.Status != "queued" && run.Status != "waiting_user" {
		if finished := parseFeishuRunTime(run.FinishedAt); !finished.IsZero() {
			end = finished
		}
	}
	if d := end.Sub(start); d > 0 {
		return d
	}
	return 0
}

func parseFeishuRunTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return ts
	}
	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		return ts
	}
	return time.Time{}
}

func feishuRunLiveAnswer(run model.Run, meta feishuDeliveryMeta) string {
	type replyPart struct {
		text     string
		retained bool
	}
	var parts []replyPart
	for _, item := range run.Items {
		switch item.Kind {
		case "text":
			if text := strings.TrimSpace(item.Text); text != "" {
				parts = append(parts, replyPart{text: text, retained: item.RetainsInCompletedRun(run.Continued)})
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
	if len(parts) == 0 {
		return ""
	}
	texts := make([]string, len(parts))
	for i, part := range parts {
		texts[i] = part.text
	}
	out := strings.Join(texts, "\n\n")
	if meta.HideLocal {
		out = redactLocalAddresses(out)
	}
	return applyReplyMentionPolicy(out, meta)
}

func feishuRunThinkingProjection(run model.Run, meta feishuDeliveryMeta) ([]string, int) {
	var entries []string
	var pendingTools []string
	toolCount := 0

	flushTools := func() {
		if len(pendingTools) == 0 {
			return
		}
		entries = append(entries, strings.Join(pendingTools, "\n"))
		pendingTools = pendingTools[:0]
	}

	// Identify non-final text items that appear before a tool call (intermediate narration).
	lastToolIdx := -1
	for i, item := range run.Items {
		if item.Kind == "tool" {
			lastToolIdx = i
		}
	}

	for i, item := range run.Items {
		switch item.Kind {
		case "reasoning":
			text := strings.TrimSpace(item.Text)
			if text == "" {
				continue
			}
			if meta.HideLocal {
				text = redactLocalAddresses(text)
			}
			flushTools()
			entries = append(entries, text)
		case "text":
			if item.RetainsInCompletedRun(run.Continued) || i >= lastToolIdx {
				continue
			}
			text := strings.TrimSpace(item.Text)
			if text == "" {
				continue
			}
			if meta.HideLocal {
				text = redactLocalAddresses(text)
			}
			flushTools()
			entries = append(entries, text)
		case "tool":
			toolCount++
			line := formatFeishuToolStep(item, meta.HideLocal)
			if line != "" {
				pendingTools = append(pendingTools, line)
			}
		}
	}
	flushTools()
	return entries, toolCount
}

func formatFeishuToolStep(item model.Item, hideLocal bool) string {
	title := strings.TrimSpace(item.Title)
	if title == "" {
		switch item.ToolAction {
		case model.ToolActionRead:
			title = "读取文件"
		case model.ToolActionEdit:
			title = "编辑文件"
		case model.ToolActionSearch:
			title = "搜索内容"
		case model.ToolActionList:
			title = "查看目录"
		case model.ToolActionCommand:
			title = "执行命令"
		case model.ToolActionImage:
			title = "查看图片"
		default:
			title = "调用工具"
		}
	}
	title = strings.Join(strings.Fields(title), " ")
	if hideLocal {
		title = redactLocalAddresses(title)
	}
	title = clipRunes(title, 120)
	switch {
	case item.Status == "running":
		return "- " + title + "（进行中）"
	case item.Status == "failed" || (item.ExitCode != nil && *item.ExitCode != 0):
		return "- " + title + "（失败）"
	default:
		return "- " + title
	}
}

func feishuThinkingTitle(status, liveAnswer string, toolCount int, elapsed time.Duration) string {
	dur := larkbot.FormatDurationZH(elapsed)
	var prefix string
	switch status {
	case "running":
		if strings.TrimSpace(liveAnswer) != "" {
			prefix = "生成中，已用 " + dur
		} else {
			prefix = "思考中，已用 " + dur
		}
	case "waiting_user":
		prefix = "等待确认，已用 " + dur
	case "completed":
		prefix = "已完成，用时 " + dur
	case "failed":
		prefix = "执行失败，用时 " + dur
	case "cancelled", "interrupted":
		prefix = "已停止，用时 " + dur
	case "unknown":
		prefix = "状态待确认，用时 " + dur
	default:
		prefix = "思考中，已用 " + dur
	}
	if toolCount > 0 {
		return fmt.Sprintf("%s · %d 次工具调用", prefix, toolCount)
	}
	return prefix
}

// Card summaries are plain text. Resolve mentions before clipping so a long
// Open ID cannot consume the preview or leave a partial tag in it.
var feishuSummaryMention = regexp.MustCompile(`<at\s+(?:user_)?id\s*=\s*["']?([^"'\s>]+)["']?\s*>([^<]*)</at>`)

func (a *App) feishuCardSummary(botID, text string) string {
	text = feishuSummaryMention.ReplaceAllStringFunc(text, func(tag string) string {
		match := feishuSummaryMention.FindStringSubmatch(tag)
		if match[1] == "all" {
			return "@所有人"
		}
		a.mu.Lock()
		name := a.cachedFeishuUserNameLocked(botID, match[1])
		a.mu.Unlock()
		if name == "" {
			name = strings.TrimSpace(match[2])
		}
		if name == "" || name == match[1] {
			return "@群成员"
		}
		return "@" + strings.TrimPrefix(name, "@")
	})
	return clipRunes(strings.Join(strings.Fields(text), " "), feishuStreamSummaryRunes)
}

func (a *App) feishuBuildLiveCardSpec(botID string, run model.Run, meta feishuDeliveryMeta, now time.Time) larkbot.ReplyCardSpec {
	answer := feishuRunLiveAnswer(run, meta)
	if !meta.ShowThinking {
		summary := a.feishuCardSummary(botID, answer)
		if summary == "" {
			summary = "正在回复…"
		}
		return larkbot.ReplyCardSpec{
			Live:      true,
			Streaming: true,
			Summary:   summary,
			Answer:    answer,
		}
	}
	entries, toolCount := feishuRunThinkingProjection(run, meta)
	title := feishuThinkingTitle(run.Status, answer, toolCount, feishuRunElapsed(run, now))
	expanded := run.Status == "running" && strings.TrimSpace(answer) == "" && len(entries) > 0
	return larkbot.ReplyCardSpec{
		Live:             true,
		Streaming:        true,
		Summary:          title,
		ThinkingTitle:    title,
		ThinkingEntries:  entries,
		ThinkingExpanded: expanded,
		Answer:           answer,
	}
}

func (a *App) feishuBuildFinalCardSpec(botID string, run model.Run, meta feishuDeliveryMeta, finalReplyText string, now time.Time) larkbot.ReplyCardSpec {
	summary := a.feishuCardSummary(botID, finalReplyText)
	if !meta.ShowThinking {
		return larkbot.ReplyCardSpec{
			Streaming: false,
			Summary:   summary,
			Answer:    finalReplyText,
		}
	}
	entries, toolCount := feishuRunThinkingProjection(run, meta)
	if len(entries) == 0 && toolCount == 0 {
		return larkbot.ReplyCardSpec{
			Streaming: false,
			Summary:   summary,
			Answer:    finalReplyText,
		}
	}
	title := feishuThinkingTitle(run.Status, finalReplyText, toolCount, feishuRunElapsed(run, now))
	return larkbot.ReplyCardSpec{
		Streaming:        false,
		Summary:          summary,
		ThinkingTitle:    title,
		ThinkingEntries:  entries,
		ThinkingExpanded: false,
		Answer:           finalReplyText,
	}
}

func (a *App) recordFeishuMissingScope(botID, scope string) {
	if botID == "" || scope == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return
	}
	idx, existing := a.findFeishuBotLocked(botID)
	if idx < 0 || !feishuScopeRequiredForSettings(existing.Settings, scope) || slices.Contains(existing.MissingScopes, scope) {
		return
	}
	bots := append([]feishuBotConfig(nil), a.feishu.bots...)
	bots[idx].MissingScopes = append(slices.Clone(existing.MissingScopes), scope)
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer cancel()
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error { return saveFeishuBots(ctx, tx, bots) }); err != nil {
		slog.Warn("could not persist missing Feishu scope", "bot", botID, "scope", scope, "error", err)
		return
	}
	a.feishu.bots = bots
}

func (a *App) clearFeishuMissingScope(botID, scope string) {
	if botID == "" || scope == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return
	}
	idx, existing := a.findFeishuBotLocked(botID)
	if idx < 0 || !slices.Contains(existing.MissingScopes, scope) {
		return
	}
	bots := append([]feishuBotConfig(nil), a.feishu.bots...)
	next := make([]string, 0, len(existing.MissingScopes))
	for _, s := range existing.MissingScopes {
		if s != scope {
			next = append(next, s)
		}
	}
	bots[idx].MissingScopes = next
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer cancel()
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error { return saveFeishuBots(ctx, tx, bots) }); err != nil {
		slog.Warn("could not clear missing Feishu scope", "bot", botID, "scope", scope, "error", err)
		return
	}
	a.feishu.bots = bots
}
