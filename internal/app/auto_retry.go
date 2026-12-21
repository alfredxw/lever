package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
)

const (
	autoRetrySettingsKey    = "auto_retry_settings"
	autoRetryReasonTrans    = "transient"
	autoRetryReasonUsage    = "usage_limit"
	maxUsageLimitAutoWaits  = 3
	maxUsageResetWaitWindow = 8 * time.Hour
	usageResetSafetyBuffer  = 10 * time.Second
	defaultUsageWaitDelay   = 5 * time.Minute
)

var defaultAutoRetrySettings = model.AutoRetrySettings{
	Enabled:             true,
	MaxTransientRetries: model.DefaultMaxTransientRetries,
	WaitForUsageReset:   true,
}

var (
	autoRetryBackoffMu     sync.RWMutex
	autoRetryBackoffDelays = []time.Duration{
		5 * time.Second,
		15 * time.Second,
		30 * time.Second,
		60 * time.Second,
		120 * time.Second,
	}
	autoRetryMinUsageDelay = 5 * time.Second
)

// SetAutoRetryDelaysForTest overrides retry delays during integration tests.
func SetAutoRetryDelaysForTest(delays []time.Duration, minUsage time.Duration) func() {
	autoRetryBackoffMu.Lock()
	prevDelays := append([]time.Duration(nil), autoRetryBackoffDelays...)
	prevMinUsage := autoRetryMinUsageDelay
	autoRetryBackoffDelays = append([]time.Duration(nil), delays...)
	autoRetryMinUsageDelay = minUsage
	autoRetryBackoffMu.Unlock()
	return func() {
		autoRetryBackoffMu.Lock()
		autoRetryBackoffDelays = prevDelays
		autoRetryMinUsageDelay = prevMinUsage
		autoRetryBackoffMu.Unlock()
	}
}

func transientBackoffDelay(attempt int) time.Duration {
	autoRetryBackoffMu.RLock()
	defer autoRetryBackoffMu.RUnlock()
	if len(autoRetryBackoffDelays) == 0 {
		return 5 * time.Second
	}
	if attempt < 0 {
		attempt = 0
	}
	if attempt >= len(autoRetryBackoffDelays) {
		return autoRetryBackoffDelays[len(autoRetryBackoffDelays)-1]
	}
	return autoRetryBackoffDelays[attempt]
}

type autoRetryTimer struct {
	timer *time.Timer
}

func autoRetrySettings(ctx context.Context, q store.Queryer) (model.AutoRetrySettings, error) {
	var raw string
	err := q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", autoRetrySettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultAutoRetrySettings, nil
	}
	if err != nil {
		return defaultAutoRetrySettings, err
	}
	var parsed model.AutoRetrySettings
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return defaultAutoRetrySettings, nil
	}
	if parsed.MaxTransientRetries < 0 || parsed.MaxTransientRetries > model.MaxTransientRetriesLimit {
		parsed.MaxTransientRetries = model.DefaultMaxTransientRetries
	}
	return parsed, nil
}

func (a *App) AutoRetrySettings(ctx context.Context) (model.AutoRetrySettings, error) {
	return autoRetrySettings(ctx, a.Store.DB)
}

func (a *App) SaveAutoRetrySettings(ctx context.Context, input model.AutoRetrySettings) (model.AutoRetrySettings, error) {
	if input.MaxTransientRetries < 0 || input.MaxTransientRetries > model.MaxTransientRetriesLimit {
		return model.AutoRetrySettings{}, invalid(fmt.Sprintf("Max transient retries must be between 0 and %d", model.MaxTransientRetriesLimit))
	}
	stored := model.AutoRetrySettings{
		Enabled:             input.Enabled,
		MaxTransientRetries: input.MaxTransientRetries,
		WaitForUsageReset:   input.WaitForUsageReset,
	}
	var clearedRuns []model.Run
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO settings(key,value) VALUES(?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, autoRetrySettingsKey, store.JSON(stored)); err != nil {
			return err
		}
		if !stored.Enabled {
			var clearErr error
			clearedRuns, clearErr = clearAllScheduledAutoRetriesTx(ctx, tx)
			if clearErr != nil {
				return clearErr
			}
		}
		return store.Event(tx, model.Event{Type: "auto-retry-settings"})
	})
	if err == nil && !stored.Enabled {
		a.mu.Lock()
		for id := range a.autoRetryTimers {
			a.cancelAutoRetryTimerLocked(id)
		}
		for _, r := range clearedRuns {
			if r.Status == "failed" {
				a.onRunTerminatedLocked(r, runTerminationOptions{})
			}
		}
		a.mu.Unlock()
	}
	return stored, err
}

func clearAllScheduledAutoRetriesTx(ctx context.Context, tx *sql.Tx) ([]model.Run, error) {
	runs, err := store.List[model.Run](ctx, tx, `SELECT data FROM runs WHERE coalesce(json_extract(data,'$.autoRetryAt'),'')<>''`)
	if err != nil {
		return nil, err
	}
	cleared := make([]model.Run, 0, len(runs))
	for _, r := range runs {
		r.AutoRetryAt = ""
		r.AutoRetryReason = ""
		if err := store.SaveRun(tx, r); err != nil {
			return nil, err
		}
		cleared = append(cleared, r)
	}
	return cleared, nil
}

var (
	fatalErrorMarkers = []string{
		"401", "403", "400", "413",
		"unauthorized", "unauthenticated",
		"invalid api key", "invalid_api_key",
		"authentication failed", "failed to authenticate",
		"oauth token has expired", "not logged in", "please run /login",
		"context_window_exceeded", "context length exceeded",
		"maximum context length", "prompt is too long",
		"model_not_found", "invalid_request_error",
		"insufficient_quota", "credit balance", "account suspended",
		"request was aborted", "executable file not found",
		"no such file or directory", "permission denied",
		"antigravity background command",
	}
	usageLimitMarkers = []string{
		"usage_limit_exceeded", "usage_limit", "usage limit",
		"hit your limit", "limit reached", "5-hour limit",
		"weekly limit", "session limit reached", "subscription limit",
		"quota exceeded", "resets at", "resets in",
	}
	transientErrorMarkers = []string{
		"408", "429", "500", "502", "503", "504", "529",
		"overloaded", "server_overloaded",
		"rate_limit_exceeded", "rate limit", "too many requests",
		"internal_server_error", "bad gateway", "service unavailable",
		"gateway timeout", "temporarily unavailable",
		"connection error", "connection lost", "connection reset",
		"connection refused", "stream disconnected",
		"response_stream_disconnected", "response_stream_connection_failed",
		"http_connection_failed", "response_too_many_failed_attempts",
		"timed out", "timeout", "econnreset", "econnrefused",
		"etimedout", "socket hang up", "fetch failed",
		"unexpected eof", "broken pipe", "no eligible upstream",
		"upstream error", "upstream connect error", "empty response",
	}
	retryAfterSecondsRe = regexp.MustCompile(`(?i)(?:retry[- ]?after|resets?\s+in|try again in)\s*[:=]?\s*(\d+)\s*(s|sec|secs|second|seconds|m|min|mins|minute|minutes|h|hr|hrs|hour|hours)?\b`)
)

// ClassifyRunError determines whether a failed run error is eligible for
// automatic transient continuation or usage-reset wakeup. Fatal user-action
// errors always take precedence and return an empty reason.
func ClassifyRunError(errText string) (reason string, hintDelay time.Duration) {
	lower := strings.ToLower(strings.TrimSpace(errText))
	if lower == "" {
		return "", 0
	}
	for _, marker := range fatalErrorMarkers {
		if containsErrorMarker(lower, marker) {
			return "", 0
		}
	}
	if m := retryAfterSecondsRe.FindStringSubmatch(lower); len(m) >= 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			unit := strings.ToLower(m[2])
			switch {
			case strings.HasPrefix(unit, "h"):
				hintDelay = time.Duration(n) * time.Hour
			case strings.HasPrefix(unit, "m"):
				hintDelay = time.Duration(n) * time.Minute
			default:
				hintDelay = time.Duration(n) * time.Second
			}
			if hintDelay > maxUsageResetWaitWindow {
				hintDelay = maxUsageResetWaitWindow
			}
		}
	}
	for _, marker := range usageLimitMarkers {
		if containsErrorMarker(lower, marker) {
			return autoRetryReasonUsage, hintDelay
		}
	}
	for _, marker := range transientErrorMarkers {
		if containsErrorMarker(lower, marker) {
			return autoRetryReasonTrans, hintDelay
		}
	}
	return "", 0
}

func containsErrorMarker(lower, marker string) bool {
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return false
	}
	// Require HTTP status context around pure 3-digit HTTP codes so unrelated
	// numbers (durations like "500 ms", semver "v1.502.0", IDs "req-400-abc")
	// are not misclassified.
	if len(marker) == 3 && marker[0] >= '0' && marker[0] <= '9' {
		for offset := 0; offset < len(lower); {
			pos := strings.Index(lower[offset:], marker)
			if pos < 0 {
				return false
			}
			start := offset + pos
			end := start + len(marker)
			leftOK := start == 0 || (!isAlphaNum(lower[start-1]) && lower[start-1] != '.' && lower[start-1] != '-' && lower[start-1] != '_')
			rightOK := end == len(lower) || (!isAlphaNum(lower[end]) && lower[end] != '.' && lower[end] != '-' && lower[end] != '_' && lower[end] != '+')
			if leftOK && rightOK && hasHTTPCodeContext(lower, start, end) {
				return true
			}
			offset = end
		}
		return false
	}
	return true
}

func hasHTTPCodeContext(lower string, start, end int) bool {
	if start == 0 {
		return true
	}
	prefix := strings.TrimSpace(lower[:start])
	for _, kw := range []string{"http", "http/1.1", "http/2", "status", "status:", "code", "code:", "error", "error:", "("} {
		if strings.HasSuffix(prefix, kw) {
			return true
		}
	}
	suffix := strings.TrimSpace(lower[end:])
	for _, kw := range []string{"unauthorized", "forbidden", "bad request", "too many requests", "internal server error", "bad gateway", "service unavailable", "gateway timeout", "request timeout"} {
		if strings.HasPrefix(suffix, kw) {
			return true
		}
	}
	return false
}

func isAlphaNum(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func (a *App) usageResetAtLocked(ctx context.Context, providerID string, nowTime time.Time) (time.Time, bool, bool) {
	config, err := configuredProvider(ctx, a.Store.DB, providerID)
	if err != nil {
		return time.Time{}, false, false
	}
	key := usageKey{id: providerID, configDir: provider.ConfigurationDirectory(config)}
	entry := a.usageEntryLocked(key, config, nowTime)
	var bestReset time.Time
	var bestUsed float64 = -1
	for _, w := range entry.windows {
		if w.ResetsAt == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, w.ResetsAt)
		if err != nil {
			t, err = time.Parse(time.RFC3339Nano, w.ResetsAt)
			if err != nil {
				continue
			}
		}
		if !t.After(nowTime) || t.Sub(nowTime) > maxUsageResetWaitWindow {
			continue
		}
		if w.UsedPercent >= 95 {
			if bestUsed < 95 || t.After(bestReset) {
				bestReset = t
				bestUsed = w.UsedPercent
			}
		} else if bestUsed < 95 && (bestReset.IsZero() || t.Before(bestReset)) {
			bestReset = t
			bestUsed = w.UsedPercent
		}
	}
	if bestReset.IsZero() {
		return time.Time{}, false, false
	}
	return bestReset.Add(usageResetSafetyBuffer), bestUsed >= 95, true
}

// scheduleAutoRetryIfEligibleLocked checks whether a freshly failed execution
// qualifies for automatic retry or usage-limit wakeup, persists AutoRetryAt,
// and arms the in-process timer. Returns true when an auto-retry was scheduled.
// Caller holds a.mu.
func (a *App) scheduleAutoRetryIfEligibleLocked(e *execution, run model.Run) bool {
	if a.closed || e.suspendForRestart || run.Status != "failed" || run.Superseded {
		return false
	}
	// External IM channel turns deliver failure notices immediately on their own channel.
	if run.Channel != nil || run.ChannelPrompt != "" {
		return false
	}
	settings, err := autoRetrySettings(a.ctx, a.Store.DB)
	if err != nil || !settings.Enabled {
		return false
	}
	var reason string
	var hintDelay time.Duration
	if run.Guardrail != nil {
		if run.Guardrail.Kind != "stall" || run.AutoRetryCount > 0 {
			return false
		}
		reason = autoRetryReasonTrans
	} else {
		reason, hintDelay = ClassifyRunError(run.Error)
		if reason == "" {
			return false
		}
	}
	nowTime := time.Now().UTC()
	var wakeAt time.Time
	switch reason {
	case autoRetryReasonTrans:
		if settings.MaxTransientRetries <= 0 || run.AutoRetryCount >= settings.MaxTransientRetries {
			return false
		}
		delay := transientBackoffDelay(run.AutoRetryCount)
		if hintDelay > delay && hintDelay <= 5*time.Minute {
			delay = hintDelay
		}
		wakeAt = nowTime.Add(delay)
	case autoRetryReasonUsage:
		if !settings.WaitForUsageReset || run.AutoRetryCount >= maxUsageLimitAutoWaits {
			return false
		}
		resetAt, exhausted, hasWindow := a.usageResetAtLocked(a.ctx, run.Selection.Provider, nowTime)
		if hasWindow && exhausted {
			wakeAt = resetAt
		} else if hintDelay > 0 {
			wakeAt = nowTime.Add(hintDelay)
		} else if hasWindow {
			wakeAt = resetAt
		} else {
			wakeAt = nowTime.Add(defaultUsageWaitDelay)
		}
		autoRetryBackoffMu.RLock()
		minDelay := autoRetryMinUsageDelay
		autoRetryBackoffMu.RUnlock()
		if wakeAt.Sub(nowTime) < minDelay {
			wakeAt = nowTime.Add(minDelay)
		}
	default:
		return false
	}

	wakeStr := wakeAt.UTC().Format(time.RFC3339Nano)
	persisted := false
	if err := a.Store.Write(context.Background(), func(tx *sql.Tx) error {
		latest, err := store.Get[model.Run](context.Background(), tx, "SELECT data FROM runs WHERE id=?", run.ID)
		if err != nil {
			return err
		}
		if latest.Status != "failed" || latest.Superseded {
			return nil
		}
		latest.AutoRetryAt = wakeStr
		latest.AutoRetryReason = reason
		persisted = true
		return store.SaveRun(tx, latest)
	}); err != nil {
		slog.Warn("persist scheduled auto-retry", "run", run.ID, "error", err)
		return false
	}
	if !persisted {
		return false
	}
	a.scheduleAutoRetryTimerLocked(run.ID, wakeAt)
	return true
}

func (a *App) scheduleAutoRetryTimerLocked(runID string, wakeAt time.Time) {
	if a.closed || runID == "" {
		return
	}
	if a.autoRetryTimers == nil {
		a.autoRetryTimers = map[string]*autoRetryTimer{}
	}
	if prev := a.autoRetryTimers[runID]; prev != nil && prev.timer != nil {
		prev.timer.Stop()
	}
	delay := time.Until(wakeAt)
	if delay < 0 {
		delay = 0
	}
	entry := &autoRetryTimer{}
	a.autoRetryTimers[runID] = entry
	entry.timer = time.AfterFunc(delay, func() {
		a.fireAutoRetry(runID, entry)
	})
}

func (a *App) cancelAutoRetryTimerLocked(runID string) {
	if entry := a.autoRetryTimers[runID]; entry != nil {
		if entry.timer != nil {
			entry.timer.Stop()
		}
		delete(a.autoRetryTimers, runID)
	}
}

// reschedulePendingAutoRetriesLocked reloads failed runs with persisted
// autoRetryAt timestamps after a process restart. Caller holds a.mu.
func (a *App) reschedulePendingAutoRetriesLocked() {
	runs, err := store.List[model.Run](a.ctx, a.Store.DB, `SELECT data FROM runs
WHERE status='failed'
  AND coalesce(json_extract(data,'$.superseded'),0)=0
  AND coalesce(json_extract(data,'$.autoRetryAt'),'')<>''
ORDER BY sequence`)
	if err != nil {
		slog.Warn("list scheduled auto-retries", "error", err)
		return
	}
	for _, run := range runs {
		wakeAt, parseErr := time.Parse(time.RFC3339Nano, run.AutoRetryAt)
		if parseErr != nil {
			continue
		}
		a.scheduleAutoRetryTimerLocked(run.ID, wakeAt)
	}
}

// CancelAutoRetry cancels any scheduled automatic continuation for a failed run.
func (a *App) CancelAutoRetry(ctx context.Context, runID string) (model.Run, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cancelAutoRetryTimerLocked(runID)
	var updated model.Run
	cleared := false
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		run, err := store.Get[model.Run](ctx, tx, "SELECT data FROM runs WHERE id=?", runID)
		if err != nil {
			return err
		}
		if run.AutoRetryAt == "" && run.AutoRetryReason == "" {
			updated = run
			return nil
		}
		run.AutoRetryAt = ""
		run.AutoRetryReason = ""
		if err := store.SaveRun(tx, run); err != nil {
			return err
		}
		updated = run
		cleared = true
		return nil
	})
	if err == nil && cleared && updated.Status == "failed" {
		a.onRunTerminatedLocked(updated, runTerminationOptions{})
	}
	return updated, err
}

func (a *App) fireAutoRetry(runID string, entry *autoRetryTimer) {
	a.mu.Lock()
	if a.closed || a.autoRetryTimers[runID] != entry {
		a.mu.Unlock()
		return
	}
	delete(a.autoRetryTimers, runID)
	a.wg.Add(1)
	defer a.wg.Done()
	defer a.mu.Unlock()

	if a.ctx.Err() != nil {
		return
	}
	settings, err := autoRetrySettings(a.ctx, a.Store.DB)
	if err != nil || !settings.Enabled {
		_ = a.clearAutoRetryFieldsLocked(runID)
		return
	}
	run, err := store.Get[model.Run](a.ctx, a.Store.DB, "SELECT data FROM runs WHERE id=?", runID)
	if err != nil || run.Status != "failed" || run.Superseded || run.AutoRetryAt == "" {
		return
	}
	if a.hasActiveSessionLocked(run.SessionID) {
		_ = a.clearAutoRetryFieldsLocked(runID)
		return
	}
	session, err := store.Get[model.Session](a.ctx, a.Store.DB, "SELECT data FROM sessions WHERE id=?", run.SessionID)
	if err != nil {
		_ = a.clearAutoRetryFieldsLocked(runID)
		return
	}
	nextCount := run.AutoRetryCount + 1
	commandID := fmt.Sprintf("auto-retry-%s-%d", run.ID, nextCount)
	if canContinueInterruptedRun(run, session) {
		if _, err := a.continueInterruptedWithCountLocked(a.ctx, run.ID, commandID, true, nextCount); err != nil {
			slog.Warn("auto-continue failed run", "run", run.ID, "attempt", nextCount, "error", err)
			_ = a.clearAutoRetryFieldsLocked(run.ID)
		}
		return
	}
	input := model.SendInput{
		CommandID:  commandID,
		ChatID:     run.ChatID,
		Text:       run.Input,
		Selection:  &run.Selection,
		References: run.References,
		Quote:      run.Quote,
	}
	for _, file := range run.Attachments {
		input.AttachmentIDs = append(input.AttachmentIDs, file.ID)
	}
	if _, err := a.sendLocked(a.ctx, input, sendOrigin{retry: &run, autoRetry: true, autoRetryCount: nextCount}); err != nil {
		slog.Warn("auto-retry failed run", "run", run.ID, "attempt", nextCount, "error", err)
		_ = a.clearAutoRetryFieldsLocked(run.ID)
	}
}

func (a *App) clearAutoRetryFieldsLocked(runID string) error {
	var clearedRun model.Run
	cleared := false
	err := a.Store.Write(context.Background(), func(tx *sql.Tx) error {
		run, err := store.Get[model.Run](context.Background(), tx, "SELECT data FROM runs WHERE id=?", runID)
		if err != nil || (run.AutoRetryAt == "" && run.AutoRetryReason == "") {
			return err
		}
		run.AutoRetryAt = ""
		run.AutoRetryReason = ""
		clearedRun = run
		cleared = true
		return store.SaveRun(tx, run)
	})
	if err == nil && cleared && clearedRun.Status == "failed" {
		a.onRunTerminatedLocked(clearedRun, runTerminationOptions{})
	}
	return err
}
