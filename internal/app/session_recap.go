package app

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"lever/internal/footprint"
	"lever/internal/model"
	"lever/internal/store"
	"lever/internal/textgen"
)

const (
	defaultSessionRecapIdleAfter = 5 * time.Minute
	maxRecapOpeningRuns          = 2
	maxRecapRecentRuns           = 4
	maxRecapOpeningRunes         = 2400
	maxRecapRecentRunes          = 4800
	maxRecapTurnInputRunes       = 600
	maxRecapTurnOutputRunes      = 900
)

// SetRecapIdleAfter overrides the quiet window before a session recap can trigger (for tests).
func (a *App) SetRecapIdleAfter(d time.Duration) {
	a.recapMu.Lock()
	a.recapIdleAfter = d
	a.recapMu.Unlock()
}

func (a *App) sessionRecapIdleWindow() time.Duration {
	a.recapMu.Lock()
	d := a.recapIdleAfter
	a.recapMu.Unlock()
	if d <= 0 {
		return defaultSessionRecapIdleAfter
	}
	return d
}

// SessionRecap returns the active, non-dismissed return summary matching the
// session's latest settled run, or nil when none applies.
func (a *App) SessionRecap(ctx context.Context, sessionID string) (*model.SessionRecap, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, nil
	}
	latest, ok, err := latestRecapCandidateRun(ctx, a.Store.ReadDB(), sessionID)
	if err != nil || !ok {
		return nil, err
	}
	rec, found, err := loadSessionRecapRow(ctx, a.Store.ReadDB(), sessionID)
	if err != nil || !found {
		return nil, err
	}
	if rec.AfterRunID != latest.ID || rec.DismissedAt != "" || strings.TrimSpace(rec.Recap) == "" {
		return nil, nil
	}
	return &rec, nil
}

// EnsureSessionRecap returns an existing recap immediately when up to date, or
// schedules a single non-blocking auxiliary text model generation when the
// session has been idle long enough and a text generator route is configured.
// It never falls back to primary coding runtimes.
func (a *App) EnsureSessionRecap(ctx context.Context, sessionID string) (model.SessionRecapEnsureResult, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return model.SessionRecapEnsureResult{}, invalid("Session ID is required")
	}
	sess, err := store.Get[model.Session](ctx, a.Store.ReadDB(), "SELECT data FROM sessions WHERE id=?", sessionID)
	if err != nil {
		return model.SessionRecapEnsureResult{}, err
	}
	settings, err := loadTextGenerationSettings(ctx, a.Store.ReadDB())
	if err != nil {
		return model.SessionRecapEnsureResult{}, err
	}
	route := settings.EffectiveRecapRoute()
	if route.Mode != "generator" {
		return model.SessionRecapEnsureResult{}, nil
	}

	// Never generate a recap while the session is actively working.
	var busy int
	if err := a.Store.ReadDB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM runs WHERE session_id=? AND status IN ('queued','starting','running','cancelling','steering')`,
		sessionID).Scan(&busy); err != nil {
		return model.SessionRecapEnsureResult{}, err
	}
	if busy > 0 {
		return model.SessionRecapEnsureResult{}, nil
	}

	latest, ok, err := latestRecapCandidateRun(ctx, a.Store.ReadDB(), sessionID)
	if err != nil || !ok {
		return model.SessionRecapEnsureResult{}, err
	}

	if rec, found, err := loadSessionRecapRow(ctx, a.Store.ReadDB(), sessionID); err == nil && found && rec.AfterRunID == latest.ID {
		if rec.DismissedAt != "" || strings.TrimSpace(rec.Recap) == "" {
			return model.SessionRecapEnsureResult{}, nil
		}
		return model.SessionRecapEnsureResult{Recap: &rec}, nil
	}

	// Only trigger once the latest settled turn has been quiet for the idle window.
	lastActivity := parseRunActivityTime(latest)
	if lastActivity.IsZero() || time.Since(lastActivity) < a.sessionRecapIdleWindow() {
		return model.SessionRecapEnsureResult{}, nil
	}

	a.recapMu.Lock()
	if a.closed {
		a.recapMu.Unlock()
		return model.SessionRecapEnsureResult{}, nil
	}
	if _, active := a.recapInFlight[sessionID]; active {
		a.recapMu.Unlock()
		return model.SessionRecapEnsureResult{Generating: true}, nil
	}
	a.recapInFlight[sessionID] = struct{}{}
	a.recapMu.Unlock()

	go a.generateAndPersistSessionRecap(sess, latest, route)
	return model.SessionRecapEnsureResult{Generating: true}, nil
}

// DismissSessionRecap marks the current recap for sessionID as dismissed so it
// stays hidden across all connected devices until a newer turn completes.
func (a *App) DismissSessionRecap(ctx context.Context, sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return invalid("Session ID is required")
	}
	sess, err := store.Get[model.Session](ctx, a.Store.ReadDB(), "SELECT data FROM sessions WHERE id=?", sessionID)
	if err != nil {
		return err
	}
	ts := now()
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`UPDATE session_recaps SET dismissed_at=? WHERE session_id=?`,
			ts, sessionID); err != nil {
			return err
		}
		return store.Event(tx, model.Event{
			Type:      "session-recap",
			AgentID:   sess.AgentID,
			ChatID:    sess.ChatID,
			SessionID: sessionID,
		})
	})
}

func (a *App) generateAndPersistSessionRecap(sess model.Session, latest model.Run, route model.TextModelRoute) {
	defer func() {
		a.recapMu.Lock()
		delete(a.recapInFlight, sess.ID)
		a.recapMu.Unlock()
	}()

	ctx := a.ctx
	gen, err := store.Get[model.TextGenerator](ctx, a.Store.ReadDB(), "SELECT data FROM text_generators WHERE id=?", route.GeneratorID)
	if err != nil || !gen.Enabled {
		return
	}
	apiKey, err := a.readTextGenSecret(gen.ID)
	if err != nil {
		return
	}
	modelID := strings.TrimSpace(route.Model)
	if modelID == "" {
		modelID = strings.TrimSpace(gen.DefaultModel)
	}
	if modelID == "" {
		return
	}

	opening, recent, err := buildSessionRecapExcerpts(ctx, a.Store.ReadDB(), sess.ID)
	if err != nil || (opening == "" && recent == "") {
		return
	}

	reqCtx, cancel := context.WithTimeout(ctx, textgen.DefaultRecapTimeout)
	defer cancel()
	select {
	case a.textGenTitleSem <- struct{}{}:
		defer func() { <-a.textGenTitleSem }()
	case <-reqCtx.Done():
		return
	}

	conn := textgen.Connection{
		Protocol: gen.Protocol,
		BaseURL:  gen.BaseURL,
		APIKey:   apiKey,
		Label:    gen.Name,
	}
	result, latencyMs, genErr := a.textGenClient.GenerateSessionRecap(reqCtx, conn, modelID, opening, recent)
	if genErr != nil {
		a.footprints.RecordOneShot(sess.ID, footprint.OutcomeFail, "recap")
		if ctx.Err() == nil {
			a.persistTextGenProbe(ctx, gen.ID, gen.UpdatedAt, model.TextGeneratorProbe{
				OK:          false,
				ProbedAt:    now(),
				TestedModel: modelID,
				Error:       textgen.ScrubSecrets(genErr.Error(), apiKey),
			})
		}
		return
	}
	a.footprints.RecordOneShot(sess.ID, footprint.OutcomeOK, "recap")
	if gen.Probe == nil || !gen.Probe.OK {
		a.persistTextGenProbe(ctx, gen.ID, gen.UpdatedAt, model.TextGeneratorProbe{
			OK:          true,
			ProbedAt:    now(),
			TestedModel: modelID,
			LatencyMs:   latencyMs,
		})
	}

	// Confirm the session did not advance to a newer run while the recap was generating.
	currentLatest, ok, err := latestRecapCandidateRun(ctx, a.Store.ReadDB(), sess.ID)
	if err != nil || !ok || currentLatest.ID != latest.ID {
		return
	}

	saved := model.SessionRecap{
		SessionID:     sess.ID,
		AfterRunID:    latest.ID,
		AfterSequence: latest.Sequence,
		Ask:           result.Ask,
		Recap:         result.Recap,
		CreatedAt:     now(),
	}
	_ = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO session_recaps(session_id, after_run_id, after_sequence, ask, recap, created_at, dismissed_at)
VALUES(?,?,?,?,?,?,'')
ON CONFLICT(session_id) DO UPDATE SET
  after_run_id=excluded.after_run_id,
  after_sequence=excluded.after_sequence,
  ask=excluded.ask,
  recap=excluded.recap,
  created_at=excluded.created_at,
  dismissed_at=CASE WHEN session_recaps.after_run_id=excluded.after_run_id THEN session_recaps.dismissed_at ELSE '' END`,
			saved.SessionID, saved.AfterRunID, saved.AfterSequence, saved.Ask, saved.Recap, saved.CreatedAt); err != nil {
			return err
		}
		return store.Event(tx, model.Event{
			Type:         "session-recap",
			AgentID:      sess.AgentID,
			ChatID:       sess.ChatID,
			SessionID:    sess.ID,
			SessionRecap: &saved,
		})
	})
}

func loadSessionRecapRow(ctx context.Context, db store.Queryer, sessionID string) (model.SessionRecap, bool, error) {
	var rec model.SessionRecap
	err := db.QueryRowContext(ctx,
		`SELECT session_id, after_run_id, after_sequence, ask, recap, created_at, dismissed_at FROM session_recaps WHERE session_id=?`,
		sessionID).Scan(&rec.SessionID, &rec.AfterRunID, &rec.AfterSequence, &rec.Ask, &rec.Recap, &rec.CreatedAt, &rec.DismissedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return model.SessionRecap{}, false, nil
	}
	if err != nil {
		return model.SessionRecap{}, false, err
	}
	return rec, true, nil
}

func latestRecapCandidateRun(ctx context.Context, db store.Queryer, sessionID string) (model.Run, bool, error) {
	run, err := store.Get[model.Run](ctx, db, `
SELECT data FROM runs
WHERE session_id=?
  AND coalesce(json_extract(data,'$.superseded'),0)=0
  AND status IN ('completed','failed','interrupted','paused','waiting_user','unknown')
ORDER BY sequence DESC LIMIT 1`, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Run{}, false, nil
	}
	if err != nil {
		return model.Run{}, false, err
	}
	return run, true, nil
}

func parseRunActivityTime(run model.Run) time.Time {
	for _, raw := range []string{run.FinishedAt, run.StartedAt, run.CreatedAt} {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return t
		}
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			return t
		}
	}
	return time.Time{}
}

func buildSessionRecapExcerpts(ctx context.Context, db store.Queryer, sessionID string) (string, string, error) {
	firstRuns, err := store.List[model.Run](ctx, db, `
SELECT data FROM runs
WHERE session_id=?
  AND coalesce(json_extract(data,'$.superseded'),0)=0
  AND status NOT IN ('queued','cancelled','steering','steered')
ORDER BY sequence ASC LIMIT ?`, sessionID, maxRecapOpeningRuns)
	if err != nil {
		return "", "", err
	}
	lastRunsDesc, err := store.List[model.Run](ctx, db, `
SELECT data FROM runs
WHERE session_id=?
  AND coalesce(json_extract(data,'$.superseded'),0)=0
  AND status NOT IN ('queued','cancelled','steering','steered')
ORDER BY sequence DESC LIMIT ?`, sessionID, maxRecapRecentRuns)
	if err != nil {
		return "", "", err
	}
	lastRuns := make([]model.Run, len(lastRunsDesc))
	for i := range lastRunsDesc {
		lastRuns[len(lastRunsDesc)-1-i] = lastRunsDesc[i]
	}
	return formatRecapRuns(firstRuns, maxRecapOpeningRunes), formatRecapRuns(lastRuns, maxRecapRecentRunes), nil
}

func formatRecapRuns(runs []model.Run, maxRunes int) string {
	var b strings.Builder
	for _, r := range runs {
		if in := strings.TrimSpace(r.Input); in != "" {
			b.WriteString("User: ")
			b.WriteString(clipRecapText(in, maxRecapTurnInputRunes))
			b.WriteString("\n")
		}
		if out := strings.TrimSpace(RunOutputText(r)); out != "" {
			b.WriteString("Assistant: ")
			b.WriteString(clipRecapText(out, maxRecapTurnOutputRunes))
			b.WriteString("\n")
		}
		switch r.Status {
		case "waiting_user":
			b.WriteString("[Status: waiting for user input or approval]\n")
		case "failed":
			b.WriteString("[Status: failed")
			if msg := strings.TrimSpace(r.Error); msg != "" {
				b.WriteString(": ")
				b.WriteString(clipRecapText(msg, 200))
			}
			b.WriteString("]\n")
		case "interrupted", "paused", "unknown":
			b.WriteString("[Status: " + r.Status + "]\n")
		}
		if utf8.RuneCountInString(b.String()) >= maxRunes {
			break
		}
	}
	return clipRecapText(strings.TrimSpace(b.String()), maxRunes)
}

func clipRecapText(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes]) + "…"
}
