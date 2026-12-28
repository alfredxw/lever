package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
)

const (
	maxRetainedContextResets    = 30
	idleContextResetMinTokens   = 150_000
	idleContextResetMinIdle     = 3 * time.Hour
	idleContextResetMinTurns    = 12
	maxCarryoverTopics          = 8
	maxCarryoverDelegations     = 8
	maxCarryoverHighlightTurns  = 4
	maxCarryoverHighlightRunes  = 110
)

func latestContextReset(session *model.Session) *model.ContextReset {
	if session == nil || len(session.ContextResets) == 0 {
		return nil
	}
	return &session.ContextResets[len(session.ContextResets)-1]
}

// ResetSessionContext inserts a quiet in-stream context boundary and rotates the
// session's underlying native session ID so the next turn starts cleanly across all
// providers while keeping the visible transcript intact.
func (a *App) ResetSessionContext(ctx context.Context, sessionID string, input model.ContextResetInput) (model.ContextResetResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.resetSessionContextLocked(ctx, sessionID, input, "manual")
}

func (a *App) resetSessionContextLocked(ctx context.Context, sessionID string, input model.ContextResetInput, trigger string) (model.ContextResetResult, error) {
	var out model.ContextResetResult
	if a.closed {
		return out, conflict("Backend is shutting down")
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return out, invalid("Session ID is required")
	}
	mode := strings.TrimSpace(input.Mode)
	if mode == "" {
		mode = "summary"
	}
	if mode != "summary" && mode != "clear" {
		return out, invalid("mode must be 'summary' or 'clear'")
	}
	if a.hasActiveSessionLocked(sessionID) {
		return out, conflict("Cannot reset context while a turn is active")
	}

	var updatedSession model.Session
	var createdReset model.ContextReset
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		session, err := store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", sessionID)
		if err != nil {
			return err
		}
		agent, err := store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", session.AgentID)
		if err != nil {
			return err
		}
		if agent.Archived {
			return conflict("Agent is archived")
		}
		currentEpoch := len(session.ContextResets)
		if input.ExpectEpoch != nil && *input.ExpectEpoch != currentEpoch {
			return conflict("Context state changed on another device; refresh and try again")
		}
		var busy bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM runs WHERE session_id=?
  AND status IN ('queued','starting','running','waiting_user','unknown','steering','cancelling','paused')
)`, session.ID).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return conflict("Cannot reset context while runs are active or queued")
		}

		var afterSeq int64
		var afterRunID string
		qErr := tx.QueryRowContext(ctx, `SELECT id, position FROM runs
WHERE session_id=? AND position IS NOT NULL AND coalesce(data->>'superseded',0)=0
  AND status NOT IN ('queued','steering','steered','cancelled')
ORDER BY position DESC LIMIT 1`, session.ID).Scan(&afterRunID, &afterSeq)
		if qErr != nil && !errors.Is(qErr, sql.ErrNoRows) {
			return qErr
		}

		if prev := latestContextReset(&session); prev != nil && prev.AfterSequence == afterSeq && session.NativeID == "" {
			return conflict("Context is already clean at the latest message")
		}

		var bullets []string
		var summary string
		if mode == "summary" {
			var prevSeq int64
			if prev := latestContextReset(&session); prev != nil {
				prevSeq = prev.AfterSequence
			}
			bullets, summary = buildContextCarryover(ctx, tx, session, prevSeq)
		}

		var prevCtx *model.ContextUsage
		if session.Runtime != nil && session.Runtime.Context != nil {
			copied := *session.Runtime.Context
			prevCtx = &copied
		}

		createdReset = model.ContextReset{
			ID:               ID(),
			Epoch:            currentEpoch + 1,
			Mode:             mode,
			Trigger:          trigger,
			AfterSequence:    afterSeq,
			AfterRunID:       afterRunID,
			Summary:          summary,
			Bullets:          bullets,
			PreviousNativeID: session.NativeID,
			PreviousContext:  prevCtx,
			CreatedAt:        now(),
		}

		session.ContextResets = append(session.ContextResets, createdReset)
		if len(session.ContextResets) > maxRetainedContextResets {
			session.ContextResets = session.ContextResets[len(session.ContextResets)-maxRetainedContextResets:]
		}
		// Clear native runtime state so every provider starts a clean session on the
		// next turn and reloads a fresh MEMORY.md snapshot.
		session.NativeID = ""
		session.Runtime = nil

		if _, err := tx.ExecContext(ctx, "UPDATE sessions SET data=? WHERE id=?", store.JSON(session), session.ID); err != nil {
			return err
		}
		if err := store.Event(tx, model.Event{
			Type:      "session-context-reset",
			AgentID:   session.AgentID,
			ChatID:    session.ChatID,
			SessionID: session.ID,
		}); err != nil {
			return err
		}
		updatedSession = session
		return nil
	})
	if err != nil {
		return out, err
	}
	a.invalidateTipForksLocked(sessionID)
	a.evictRuntimeSessionsAsync(provider.EvictFilter{SessionID: sessionID})
	out = model.ContextResetResult{
		Session: updatedSession,
		Reset:   createdReset,
	}
	return out, nil
}

// UndoSessionContextReset reverts the most recent manual context reset as long as
// no newer message has been sent after that boundary.
func (a *App) UndoSessionContextReset(ctx context.Context, sessionID, resetID string) (model.Session, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out model.Session
	if a.closed {
		return out, conflict("Backend is shutting down")
	}
	sessionID = strings.TrimSpace(sessionID)
	resetID = strings.TrimSpace(resetID)
	if sessionID == "" {
		return out, invalid("Session ID is required")
	}
	if a.hasActiveSessionLocked(sessionID) {
		return out, conflict("Cannot undo context reset while a turn is active")
	}

	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		session, err := store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", sessionID)
		if err != nil {
			return err
		}
		last := latestContextReset(&session)
		if last == nil {
			return conflict("No context reset to undo")
		}
		if resetID != "" && last.ID != resetID {
			return conflict("Only the latest context reset can be undone")
		}
		if last.Trigger == "idle" {
			return conflict("Automatic idle resets cannot be undone")
		}
		var hasNewer bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM runs WHERE session_id=? AND position IS NOT NULL AND position>?
  AND status NOT IN ('cancelled','steered')
)`, session.ID, last.AfterSequence).Scan(&hasNewer); err != nil {
			return err
		}
		if hasNewer {
			return conflict("Cannot undo context reset after sending a new message")
		}

		session.NativeID = last.PreviousNativeID
		if last.PreviousContext != nil {
			ctxCopy := *last.PreviousContext
			session.Runtime = &model.SessionRuntime{
				Context:        &ctxCopy,
				MemoryInjected: session.NativeID != "",
			}
		} else {
			session.Runtime = nil
		}
		session.ContextResets = session.ContextResets[:len(session.ContextResets)-1]

		if _, err := tx.ExecContext(ctx, "UPDATE sessions SET data=? WHERE id=?", store.JSON(session), session.ID); err != nil {
			return err
		}
		if err := store.Event(tx, model.Event{
			Type:      "session-context-reset",
			AgentID:   session.AgentID,
			ChatID:    session.ChatID,
			SessionID: session.ID,
		}); err != nil {
			return err
		}
		out = session
		return nil
	})
	return out, err
}

func buildContextCarryover(ctx context.Context, tx *sql.Tx, session model.Session, prevResetSeq int64) ([]string, string) {
	var bullets []string
	var sections []string

	// 1. Genuinely active/unfinished Topics in the same Chat (prevents Master from losing track of active sub-topics).
	topicRows, err := tx.QueryContext(ctx, `SELECT s.data FROM sessions s
WHERE s.chat_id=? AND s.kind='topic'
  AND EXISTS(
    SELECT 1 FROM runs r
    WHERE r.session_id=s.id
      AND r.status IN ('starting','running','waiting_user','queued','paused','cancelling','unknown')
  )
ORDER BY s.rowid DESC LIMIT ?`, session.ChatID, maxCarryoverTopics)
	if err == nil {
		var topicLines []string
		for topicRows.Next() {
			var raw string
			if err := topicRows.Scan(&raw); err != nil {
				continue
			}
			var topic model.Session
			if err := json.Unmarshal([]byte(raw), &topic); err != nil {
				continue
			}
			title := strings.TrimSpace(topic.Title)
			if title == "" {
				continue
			}
			var latestStatus string
			_ = tx.QueryRowContext(ctx, `SELECT status FROM runs WHERE session_id=? ORDER BY sequence DESC LIMIT 1`, topic.ID).Scan(&latestStatus)
			if latestStatus != "" {
				topicLines = append(topicLines, fmt.Sprintf("%s (%s)", truncateRunes(title, 60), latestStatus))
			} else {
				topicLines = append(topicLines, truncateRunes(title, 60))
			}
		}
		topicRows.Close()
		if len(topicLines) > 0 {
			bullets = append(bullets, "进行中话题："+strings.Join(topicLines[:min(3, len(topicLines))], "、"))
			sections = append(sections, "Active Topics in this Chat:\n- "+strings.Join(topicLines, "\n- "))
		}
	}

	// 2. Active/recent delegated runs spawned from this Chat.
	delegRows, err := tx.QueryContext(ctx, `SELECT s.data, r.status, a.data FROM sessions s
JOIN runs pr ON pr.id=s.data->>'parentRunId'
JOIN runs r ON r.session_id=s.id AND r.sequence=(SELECT MAX(sequence) FROM runs WHERE session_id=s.id)
LEFT JOIN agents a ON a.id=s.data->>'agentId'
WHERE pr.chat_id=? AND r.status IN ('queued','starting','running','waiting_user','paused')
ORDER BY r.rowid DESC LIMIT ?`, session.ChatID, maxCarryoverDelegations)
	if err == nil {
		var delegLines []string
		for delegRows.Next() {
			var sRaw, status string
			var aRaw sql.NullString
			if err := delegRows.Scan(&sRaw, &status, &aRaw); err != nil {
				continue
			}
			var ds model.Session
			if err := json.Unmarshal([]byte(sRaw), &ds); err != nil {
				continue
			}
			agentName := ds.AgentID
			if aRaw.Valid {
				var ag model.Agent
				if json.Unmarshal([]byte(aRaw.String), &ag) == nil && ag.Name != "" {
					agentName = ag.Name
				}
			}
			title := strings.TrimSpace(ds.Title)
			if title == "" {
				title = "Delegated task"
			}
			delegLines = append(delegLines, fmt.Sprintf("%s: %s (%s)", agentName, truncateRunes(title, 54), status))
		}
		delegRows.Close()
		if len(delegLines) > 0 {
			bullets = append(bullets, "在途委派："+strings.Join(delegLines[:min(3, len(delegLines))], "、"))
			sections = append(sections, "In-flight Delegations:\n- "+strings.Join(delegLines, "\n- "))
		}
	}

	// 3. Recent main conversation highlights since previous context reset.
	runRows, err := tx.QueryContext(ctx, `SELECT data FROM runs
WHERE session_id=? AND position IS NOT NULL AND position>?
  AND coalesce(data->>'superseded',0)=0
  AND status NOT IN ('queued','steering','steered','cancelled')
ORDER BY position DESC LIMIT ?`, session.ID, prevResetSeq, maxCarryoverHighlightTurns)
	if err == nil {
		var highlights []string
		for runRows.Next() {
			var raw string
			if err := runRows.Scan(&raw); err != nil {
				continue
			}
			var r model.Run
			if err := json.Unmarshal([]byte(raw), &r); err != nil {
				continue
			}
			in := strings.TrimSpace(r.Input)
			if in == "" || strings.HasPrefix(in, "/compact") {
				continue
			}
			in = strings.Join(strings.Fields(in), " ")
			highlights = append(highlights, truncateRunes(in, maxCarryoverHighlightRunes))
		}
		runRows.Close()
		// Reverse back into chronological order.
		for i, j := 0, len(highlights)-1; i < j; i, j = i+1, j-1 {
			highlights[i], highlights[j] = highlights[j], highlights[i]
		}
		if len(highlights) > 0 {
			bullets = append(bullets, "近期讨论："+strings.Join(highlights, "；"))
			sections = append(sections, "Recent Main Chat Highlights:\n- "+strings.Join(highlights, "\n- "))
		}
	}

	if len(bullets) == 0 {
		bullets = []string{"已刷新长期记忆快照，可直接在下方继续对话。"}
	}
	return bullets, strings.Join(sections, "\n\n")
}

func formatContextResetPrompt(reset *model.ContextReset) string {
	if reset == nil || reset.Mode != "summary" {
		return ""
	}
	var b strings.Builder
	b.WriteString("The main conversation context was cleanly rotated at this point to stay fast and focused. Earlier turns remain visible to the user and searchable via `lever search` or `lever session history` if exact details are ever needed.\n")
	if strings.TrimSpace(reset.Summary) != "" {
		b.WriteString("\n<context_carryover>\n")
		b.WriteString(strings.TrimSpace(reset.Summary))
		b.WriteString("\n</context_carryover>")
	}
	return b.String()
}

// checkIdleContextResets silently rotates heavy main sessions that have been idle
// for at least 3 hours with no active work, pending approvals, or active watches.
func (a *App) checkIdleContextResets() {
	tick := time.NewTicker(5 * time.Minute)
	defer tick.Stop()
	for a.ctx.Err() == nil {
		if err := a.resetIdleMainSessions(a.ctx, time.Now()); err != nil && a.ctx.Err() == nil {
			slog.Warn("check idle context resets", "error", err)
		}
		select {
		case <-a.ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (a *App) resetIdleMainSessions(ctx context.Context, at time.Time) error {
	cutoff := at.Add(-idleContextResetMinIdle).UTC().Format(time.RFC3339)
	type candidate struct {
		SessionID string `json:"sessionId"`
		ChatID    string `json:"chatId"`
		Epoch     int    `json:"epoch"`
	}
	candidates, err := store.List[candidate](ctx, a.Store.ReadDB(), `SELECT json_object(
	'sessionId', s.id,
	'chatId', s.chat_id,
	'epoch', coalesce(json_array_length(s.data, '$.contextResets'), 0)
)
FROM sessions s
JOIN chats c ON c.id=s.chat_id
JOIN agents a ON a.id=c.agent_id
JOIN runs r ON r.session_id=s.id AND r.sequence=(SELECT MAX(sequence) FROM runs WHERE session_id=s.id)
WHERE s.kind='main'
  AND s.data->>'nativeId'<>''
  AND coalesce(s.data->>'$.runtime.context.used', 0) >= ?
  AND coalesce(s.data->>'queuePaused', 0)=0
  AND coalesce(s.data->>'$.runtime.goal.status', '')<>'active'
  AND coalesce(a.data->>'archived', 0)=0
  AND c.data->>'channel' IS NULL
  AND c.data->>'taskId' IS NULL
  AND s.data->>'parentRunId' IS NULL
  AND r.status='completed'
  AND coalesce(r.data->>'finishedAt', '') <> ''
  AND r.data->>'finishedAt' <= ?
  AND NOT EXISTS(SELECT 1 FROM runs b WHERE b.session_id=s.id AND b.status IN ('queued','starting','running','waiting_user','unknown','steering','cancelling','paused'))
  AND NOT EXISTS(SELECT 1 FROM requests req WHERE req.chat_id=s.chat_id AND req.status='pending')
  AND NOT EXISTS(SELECT 1 FROM automations w WHERE w.state='active' AND json_extract(w.data,'$.destination.mode')='session' AND json_extract(w.data,'$.destination.sessionId')=s.id)
  AND NOT EXISTS(
    SELECT 1 FROM sessions ds
    JOIN runs pr ON pr.id=ds.data->>'parentRunId'
    JOIN runs dr ON dr.session_id=ds.id
    WHERE pr.chat_id=s.chat_id AND dr.status IN ('queued','starting','running','waiting_user','paused')
  )`, idleContextResetMinTokens, cutoff)
	if err != nil || len(candidates) == 0 {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil
	}
	for _, c := range candidates {
		if a.hasActiveSessionLocked(c.SessionID) {
			continue
		}
		var sinceReset int
		var lastAfterSeq int64
		sess, err := store.Get[model.Session](ctx, a.Store.ReadDB(), "SELECT data FROM sessions WHERE id=?", c.SessionID)
		if err != nil {
			continue
		}
		if prev := latestContextReset(&sess); prev != nil {
			lastAfterSeq = prev.AfterSequence
		}
		if err := a.Store.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM runs
WHERE session_id=? AND position IS NOT NULL AND position>?
  AND status='completed' AND coalesce(data->>'superseded',0)=0`, c.SessionID, lastAfterSeq).Scan(&sinceReset); err != nil {
			continue
		}
		if sinceReset < idleContextResetMinTurns {
			continue
		}
		epoch := c.Epoch
		if _, err := a.resetSessionContextLocked(ctx, c.SessionID, model.ContextResetInput{
			Mode:        "summary",
			ExpectEpoch: &epoch,
		}, "idle"); err != nil {
			slog.Warn("idle context reset skipped", "session", c.SessionID, "error", err)
		}
	}
	return nil
}
