package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

type sessionPRWatchRow struct {
	SessionID           string
	ChatID              string
	AgentID             string
	Provider            string
	Host                string
	Repo                string
	PRNumber            int
	HeadSHA             string
	State               string
	Enabled             bool
	NextPollAt          int64
	ConsecutiveFailures int
	PausedReason        string
	Binding             model.SessionPRBinding
	UpdatedAt           string
}

func (a *App) GetPRWatchAlert(ctx context.Context, alertID string) (model.PRWatchAlert, error) {
	alertID = strings.TrimSpace(alertID)
	if alertID == "" {
		return model.PRWatchAlert{}, invalid("Alert ID is required")
	}
	var raw string
	err := a.Store.ReadDB().QueryRowContext(ctx, `SELECT data FROM pr_watch_alerts WHERE id=?`, alertID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return model.PRWatchAlert{}, notFound("PR watch alert not found")
	}
	if err != nil {
		return model.PRWatchAlert{}, err
	}
	var alert model.PRWatchAlert
	if err := json.Unmarshal([]byte(raw), &alert); err != nil {
		return model.PRWatchAlert{}, err
	}
	return alert, nil
}

func (a *App) ListOpenPRAlerts(ctx context.Context) ([]model.PRWatchAlert, error) {
	rows, err := a.Store.ReadDB().QueryContext(ctx,
		`SELECT data FROM pr_watch_alerts WHERE status='open' ORDER BY updated_at DESC, id ASC LIMIT 200`,
	)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return []model.PRWatchAlert{}, nil
		}
		return nil, err
	}
	defer rows.Close()
	out := make([]model.PRWatchAlert, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var alert model.PRWatchAlert
		if err := json.Unmarshal([]byte(raw), &alert); err != nil {
			continue
		}
		if alert.ProviderKind == "" || alert.ProviderName == "" {
			alert.ProviderKind, alert.ProviderName = a.gitForgeMeta(ctx, alert.Provider, alert.ProviderKind, alert.ProviderName)
		}
		out = append(out, alert)
	}
	return out, rows.Err()
}

func (a *App) ListSessionPRAlerts(ctx context.Context, sessionID string) ([]model.PRWatchAlert, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return []model.PRWatchAlert{}, nil
	}
	rows, err := a.Store.ReadDB().QueryContext(ctx,
		`SELECT data FROM pr_watch_alerts WHERE session_id=? AND status IN ('open','sent') ORDER BY updated_at DESC, id ASC LIMIT 50`,
		sessionID,
	)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return []model.PRWatchAlert{}, nil
		}
		return nil, err
	}
	defer rows.Close()
	out := make([]model.PRWatchAlert, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var alert model.PRWatchAlert
		if err := json.Unmarshal([]byte(raw), &alert); err != nil {
			continue
		}
		if alert.ProviderKind == "" || alert.ProviderName == "" {
			alert.ProviderKind, alert.ProviderName = a.gitForgeMeta(ctx, alert.Provider, alert.ProviderKind, alert.ProviderName)
		}
		out = append(out, alert)
	}
	return out, rows.Err()
}

type prRowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func getSessionPRWatchTx(ctx context.Context, q prRowQuerier, sessionID string) (sessionPRWatchRow, bool, error) {
	var row sessionPRWatchRow
	var enabled int
	var raw string
	err := q.QueryRowContext(ctx,
		`SELECT session_id, chat_id, agent_id, provider, host, repo, pr_number, head_sha, state, enabled, next_poll_at, consecutive_failures, paused_reason, data, updated_at
		 FROM session_pr_watches WHERE session_id=?`,
		sessionID,
	).Scan(
		&row.SessionID, &row.ChatID, &row.AgentID, &row.Provider, &row.Host, &row.Repo,
		&row.PRNumber, &row.HeadSHA, &row.State, &enabled, &row.NextPollAt,
		&row.ConsecutiveFailures, &row.PausedReason, &raw, &row.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return sessionPRWatchRow{}, false, nil
	}
	if err != nil {
		return sessionPRWatchRow{}, false, err
	}
	row.Enabled = enabled != 0
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &row.Binding)
	}
	return row, true, nil
}

func saveSessionPRWatchTx(ctx context.Context, tx *sql.Tx, row sessionPRWatchRow) error {
	enabled := 0
	if row.Enabled {
		enabled = 1
	}
	if row.UpdatedAt == "" {
		row.UpdatedAt = now()
	}
	row.Binding.WatchEnabled = row.Enabled
	row.Binding.WatchPausedReason = row.PausedReason
	row.Binding.ConsecutiveFailures = row.ConsecutiveFailures
	row.Binding.UpdatedAt = row.UpdatedAt
	raw := store.JSON(row.Binding)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO session_pr_watches(session_id, chat_id, agent_id, provider, host, repo, pr_number, head_sha, state, enabled, next_poll_at, consecutive_failures, paused_reason, data, updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(session_id) DO UPDATE SET
		   chat_id=excluded.chat_id,
		   agent_id=excluded.agent_id,
		   provider=excluded.provider,
		   host=excluded.host,
		   repo=excluded.repo,
		   pr_number=excluded.pr_number,
		   head_sha=excluded.head_sha,
		   state=excluded.state,
		   enabled=excluded.enabled,
		   next_poll_at=excluded.next_poll_at,
		   consecutive_failures=excluded.consecutive_failures,
		   paused_reason=excluded.paused_reason,
		   data=excluded.data,
		   updated_at=excluded.updated_at`,
		row.SessionID, row.ChatID, row.AgentID, row.Provider, row.Host, row.Repo,
		row.PRNumber, row.HeadSHA, row.State, enabled, row.NextPollAt,
		row.ConsecutiveFailures, row.PausedReason, raw, row.UpdatedAt,
	); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx,
		`UPDATE sessions SET data=json_set(data,'$.prBinding',json(?)) WHERE id=?`,
		raw, row.SessionID,
	)
	return err
}

func upsertPRWatchAlertTx(ctx context.Context, tx *sql.Tx, alert model.PRWatchAlert) (model.PRWatchAlert, bool, error) {
	ts := now()
	var existingID, existingStatus, existingRaw string
	err := tx.QueryRowContext(ctx,
		`SELECT id, status, data FROM pr_watch_alerts WHERE session_id=? AND dedupe_key=?`,
		alert.SessionID, alert.DedupeKey,
	).Scan(&existingID, &existingStatus, &existingRaw)
	if errors.Is(err, sql.ErrNoRows) {
		if alert.ID == "" {
			alert.ID = "pra-" + ID()
		}
		if alert.Status == "" {
			alert.Status = "open"
		}
		alert.CreatedAt = ts
		alert.UpdatedAt = ts
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO pr_watch_alerts(id, session_id, chat_id, agent_id, dedupe_key, kind, head_sha, status, data, created_at, updated_at)
			 VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			alert.ID, alert.SessionID, alert.ChatID, alert.AgentID, alert.DedupeKey,
			alert.Kind, alert.HeadSHA, alert.Status, store.JSON(alert), alert.CreatedAt, alert.UpdatedAt,
		); err != nil {
			return model.PRWatchAlert{}, false, err
		}
		return alert, true, nil
	}
	if err != nil {
		return model.PRWatchAlert{}, false, err
	}
	var existing model.PRWatchAlert
	_ = json.Unmarshal([]byte(existingRaw), &existing)
	alert.ID = existingID
	alert.CreatedAt = existing.CreatedAt
	if alert.CreatedAt == "" {
		alert.CreatedAt = ts
	}
	// If already sent for this exact dedupe key and content did not change, keep status='sent'.
	if existingStatus == "sent" && existing.Title == alert.Title && existing.Summary == alert.Summary && existing.LogExcerpt == alert.LogExcerpt {
		return existing, false, nil
	}
	// If resolved earlier and the same exact dedupe key didn't change, don't reopen
	// unless summary changed or this is a watch_paused alert reopening after a new auth failure.
	if existingStatus == "resolved" && alert.Kind != "watch_paused" && existing.Title == alert.Title && existing.Summary == alert.Summary {
		return existing, false, nil
	}
	if alert.Status == "" {
		alert.Status = "open"
	}
	if existingStatus == "sent" && existing.Summary == alert.Summary && existing.LogExcerpt == alert.LogExcerpt {
		alert.Status = "sent"
		alert.SentAt = existing.SentAt
	}
	alert.UpdatedAt = ts
	changed := existing.Title != alert.Title || existing.Summary != alert.Summary || existing.LogExcerpt != alert.LogExcerpt || existingStatus != alert.Status
	if !changed {
		return existing, false, nil
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE pr_watch_alerts SET head_sha=?, status=?, data=?, updated_at=? WHERE id=?`,
		alert.HeadSHA, alert.Status, store.JSON(alert), alert.UpdatedAt, alert.ID,
	); err != nil {
		return model.PRWatchAlert{}, false, err
	}
	return alert, true, nil
}

func resolveSupersededPRAlertsTx(ctx context.Context, tx *sql.Tx, sessionID, kind, keepDedupeKey string) (int, error) {
	ts := now()
	rows, err := tx.QueryContext(ctx,
		`SELECT id, data FROM pr_watch_alerts WHERE session_id=? AND kind=? AND dedupe_key<>? AND status IN ('open','sent')`,
		sessionID, kind, keepDedupeKey,
	)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type target struct {
		id    string
		alert model.PRWatchAlert
	}
	var targets []target
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return 0, err
		}
		var alert model.PRWatchAlert
		_ = json.Unmarshal([]byte(raw), &alert)
		alert.Status = "resolved"
		alert.UpdatedAt = ts
		targets = append(targets, target{id: id, alert: alert})
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, t := range targets {
		if _, err := tx.ExecContext(ctx,
			`UPDATE pr_watch_alerts SET status='resolved', data=?, updated_at=? WHERE id=?`,
			store.JSON(t.alert), ts, t.id,
		); err != nil {
			return 0, err
		}
	}
	return len(targets), nil
}

func resolveSessionPRAlertsTx(ctx context.Context, tx *sql.Tx, sessionID string, keepHeadSHA string, onlyKind string) (int, error) {
	ts := now()
	rows, err := tx.QueryContext(ctx,
		`SELECT id, head_sha, kind, data FROM pr_watch_alerts WHERE session_id=? AND status IN ('open','sent')`,
		sessionID,
	)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type target struct {
		id    string
		alert model.PRWatchAlert
	}
	var targets []target
	for rows.Next() {
		var id, sha, kind, raw string
		if err := rows.Scan(&id, &sha, &kind, &raw); err != nil {
			return 0, err
		}
		if keepHeadSHA != "" && sha == keepHeadSHA {
			continue
		}
		if onlyKind != "" && kind != onlyKind {
			continue
		}
		var alert model.PRWatchAlert
		_ = json.Unmarshal([]byte(raw), &alert)
		alert.Status = "resolved"
		alert.UpdatedAt = ts
		targets = append(targets, target{id: id, alert: alert})
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, t := range targets {
		if _, err := tx.ExecContext(ctx,
			`UPDATE pr_watch_alerts SET status='resolved', data=?, updated_at=? WHERE id=?`,
			store.JSON(t.alert), ts, t.id,
		); err != nil {
			return 0, err
		}
	}
	return len(targets), nil
}

func listDueSessionPRWatches(ctx context.Context, db *sql.DB, nowUnix int64, limit int) ([]sessionPRWatchRow, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := db.QueryContext(ctx,
		`SELECT session_id, chat_id, agent_id, provider, host, repo, pr_number, head_sha, state, enabled, next_poll_at, consecutive_failures, paused_reason, data, updated_at
		 FROM session_pr_watches WHERE enabled=1 AND next_poll_at<=? ORDER BY next_poll_at ASC LIMIT ?`,
		nowUnix, limit,
	)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	var out []sessionPRWatchRow
	for rows.Next() {
		var row sessionPRWatchRow
		var enabled int
		var raw string
		if err := rows.Scan(
			&row.SessionID, &row.ChatID, &row.AgentID, &row.Provider, &row.Host, &row.Repo,
			&row.PRNumber, &row.HeadSHA, &row.State, &enabled, &row.NextPollAt,
			&row.ConsecutiveFailures, &row.PausedReason, &raw, &row.UpdatedAt,
		); err != nil {
			return nil, err
		}
		row.Enabled = enabled != 0
		if raw != "" {
			_ = json.Unmarshal([]byte(raw), &row.Binding)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func deleteSessionPRWatchTx(ctx context.Context, tx *sql.Tx, sessionID string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_pr_watches WHERE session_id=?`, sessionID); err != nil {
		return err
	}
	_, _ = resolveSessionPRAlertsTx(ctx, tx, sessionID, "", "")
	_, err := tx.ExecContext(ctx, `UPDATE sessions SET data=json_remove(data,'$.prBinding') WHERE id=?`, sessionID)
	return err
}

func (a *App) DismissPRWatchAlert(ctx context.Context, alertID string) error {
	alertID = strings.TrimSpace(alertID)
	if alertID == "" {
		return invalid("Alert ID is required")
	}
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		var raw, sessionID, chatID string
		err := tx.QueryRowContext(ctx, `SELECT session_id, chat_id, data FROM pr_watch_alerts WHERE id=?`, alertID).Scan(&sessionID, &chatID, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var alert model.PRWatchAlert
		_ = json.Unmarshal([]byte(raw), &alert)
		alert.Status = "resolved"
		alert.UpdatedAt = now()
		if _, err := tx.ExecContext(ctx, `UPDATE pr_watch_alerts SET status='resolved', data=?, updated_at=? WHERE id=?`, store.JSON(alert), alert.UpdatedAt, alertID); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "pr-alert", ChatID: chatID, SessionID: sessionID})
	})
}

func prWatchShortSHA(sha string) string {
	sha = strings.TrimSpace(sha)
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func nextPRPollInterval(state string, hasRunningChecks bool, updatedAt string, activeCount int) time.Duration {
	if hasRunningChecks {
		if activeCount > 2 {
			return 45 * time.Second
		}
		return 30 * time.Second
	}
	if state == "draft" {
		return 10 * time.Minute
	}
	if updatedAt != "" {
		if ts, err := time.Parse(time.RFC3339, updatedAt); err == nil {
			age := time.Since(ts)
			if age < 15*time.Minute {
				return 45 * time.Second
			}
			if age > 2*time.Hour {
				return 10 * time.Minute
			}
		}
	}
	return 2 * time.Minute
}
