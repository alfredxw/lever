package app

import (
	"context"
	"database/sql"
	"log/slog"
	"slices"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

const (
	sidebarAutoClearPollInterval   = 60 * time.Second
	sidebarAutoClearSettingsSettle = 3 * time.Second
)

func (a *App) wakeSidebarAutoClear() {
	if a.autoClearWake == nil {
		return
	}
	select {
	case a.autoClearWake <- struct{}{}:
	default:
	}
}

func (a *App) runSidebarAutoClear() {
	defer a.wg.Done()
	// Give the host a brief warm-up window after boot so Desktop UI presence
	// heartbeats can register open tabs before the first background sweep.
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for a.ctx.Err() == nil {
		select {
		case <-a.ctx.Done():
			return
		case <-a.autoClearWake:
			// Give users a brief settle window while adjusting auto-clear
			// duration in Settings before sweeping on an intermediate default.
			timer.Stop()
			timer.Reset(sidebarAutoClearSettingsSettle)
			continue
		case <-timer.C:
		}
		if _, err := a.RunAutoClearSweep(a.ctx, time.Now()); err != nil && a.ctx.Err() == nil {
			slog.Warn("sidebar auto-clear sweep failed", "error", err)
		}
		timer.Reset(sidebarAutoClearPollInterval)
	}
}

func parseConversationTimestampMs(raw string) int64 {
	if raw == "" {
		return 0
	}
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		ms := ts.UnixMilli()
		if ms > 0 {
			return ms
		}
	}
	return 0
}

func conversationAutoClearBaseMs(c model.Conversation, chatCreatedAt, chatUpdatedAt string) int64 {
	sessionActivityMs := max(
		parseConversationTimestampMs(c.FinishedAt),
		parseConversationTimestampMs(c.MessageAt),
		c.ReadAt,
	)
	if sessionActivityMs > 0 {
		return sessionActivityMs
	}
	if created := parseConversationTimestampMs(c.CreatedAt); created > 0 {
		return created
	}
	if updated := parseConversationTimestampMs(chatUpdatedAt); updated > 0 {
		return updated
	}
	return parseConversationTimestampMs(chatCreatedAt)
}

// RunAutoClearSweep evaluates all idle, read, unpinned, unprotected sessions
// against the configured SidebarAutoClearMinutes threshold and clears any due
// sessions directly on the Host so Desktop and mobile stay consistent even
// when Desktop UI is closed or asleep.
func (a *App) RunAutoClearSweep(ctx context.Context, now time.Time) (int, error) {
	settings, err := a.TaskReminderSettings(ctx)
	if err != nil {
		return 0, err
	}
	if settings.SidebarAutoClearMinutes == nil || *settings.SidebarAutoClearMinutes <= 0 {
		return 0, nil
	}
	thresholdMs := int64(*settings.SidebarAutoClearMinutes) * int64(time.Minute/time.Millisecond)
	nowMs := now.UnixMilli()
	openDesktopSessions := a.DesktopOpenSessionsSnapshot()

	tx, err := a.Store.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	conversations, err := store.List[model.Conversation](ctx, tx, store.ConversationQuery+" WHERE s.activity IS NOT NULL")
	if err != nil {
		return 0, err
	}
	if len(conversations) == 0 {
		return 0, nil
	}

	// Load chat timestamps for fallback inactivity baseline.
	type chatTimes struct {
		createdAt string
		updatedAt string
	}
	chatTimesByID := make(map[string]chatTimes)
	if rows, qerr := tx.QueryContext(ctx, `SELECT id, COALESCE(json_extract(data,'$.createdAt'),''), COALESCE(json_extract(data,'$.updatedAt'),'') FROM chats`); qerr == nil {
		for rows.Next() {
			var id, createdAt, updatedAt string
			if rows.Scan(&id, &createdAt, &updatedAt) == nil {
				chatTimesByID[id] = chatTimes{createdAt: createdAt, updatedAt: updatedAt}
			}
		}
		_ = rows.Close()
	}

	protectedAttention, err := ProtectedAttentionSessionsTx(ctx, tx)
	if err != nil {
		return 0, err
	}

	due := make([]model.ClearMark, 0)
	for _, c := range conversations {
		// Skip background-only or activity-less sessions.
		if c.BackgroundOnly || (c.UnreadSequence <= 0 && c.MessageAt == "") {
			continue
		}
		// Skip already cleared sessions.
		if c.ClearedSequence > 0 && c.UnreadSequence <= c.ClearedSequence {
			continue
		}
		// Skip pinned sessions.
		if c.PinnedAt > 0 {
			continue
		}
		// Skip unread (ordinary or manual unread) sessions.
		if c.UnreadSequence > 0 && c.ReadSequence < c.UnreadSequence {
			continue
		}
		if c.ManualUnreadSequence > 0 && c.ManualUnreadSequence >= c.UnreadSequence {
			continue
		}
		// Live runs and watches are checked again inside the write transaction.
		if protectedAttention[c.ID] {
			continue
		}
		if _, open := openDesktopSessions[c.ID]; open {
			continue
		}
		ct := chatTimesByID[c.ChatID]
		baseMs := conversationAutoClearBaseMs(c, ct.createdAt, ct.updatedAt)
		if baseMs <= 0 || nowMs-baseMs < thresholdMs {
			continue
		}
		due = append(due, model.ClearMark{
			SessionID: c.ID,
			Sequence:  max(c.UnreadSequence, int64(1)),
		})
	}
	_ = tx.Rollback()

	// A long offline period may leave more than one request's worth of work.
	cleared := 0
	for batch := range slices.Chunk(due, maxClearMarks) {
		result, err := a.markSessionsCleared(ctx, batch, true)
		if err != nil {
			return cleared, err
		}
		cleared += len(result.Applied)
	}
	return cleared, nil
}

// Manual clear can stop a paused run. Automatic sweeps must never do so.
// Check watches and pauses in the same transaction as the clear and fail
// closed if any protection cannot be read.
func autoClearProtectedTx(ctx context.Context, tx *sql.Tx) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT session_id FROM runs WHERE status='paused'
UNION ALL
SELECT bound_session_id FROM automations WHERE state='active' AND bound_session_id<>''
UNION ALL
SELECT je.value FROM automations a, json_each(a.bound_sessions) je
WHERE a.state='active' AND je.value<>''
UNION ALL
SELECT data->>'$.destination.sessionId' FROM automations WHERE state='active'
AND data->>'$.destination.mode'='session' AND data->>'$.destination.sessionId'<>''
UNION ALL
SELECT session_id FROM session_pr_watches WHERE enabled=1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	protected := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		protected[id] = true
	}
	return protected, rows.Err()
}
