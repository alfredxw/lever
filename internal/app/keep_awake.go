package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"time"

	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/store"
)

const (
	keepAwakeSettingsKey   = "keep_awake_settings"
	keepAwakeReleaseGrace  = 60 * time.Second
	keepAwakePostRunGrace  = 5 * time.Minute
	keepAwakePowerCacheTTL = 15 * time.Second
)

type keepAwakeRuntimeStatus struct {
	active    bool
	reason    string
	onACPower *bool
}

var defaultKeepAwakeSettings = model.KeepAwakeSettings{
	Enabled: true,
	Mode:    model.KeepAwakeRemoteAC,
}

func normalizeKeepAwakeSettings(in model.KeepAwakeSettings) (model.KeepAwakeSettings, error) {
	mode := model.KeepAwakeMode(strings.TrimSpace(string(in.Mode)))
	switch mode {
	case "":
		if in.Enabled {
			mode = model.KeepAwakeRemoteAC
		} else {
			mode = model.KeepAwakeOff
		}
	case model.KeepAwakeOff, model.KeepAwakeActive, model.KeepAwakeRemoteAC, model.KeepAwakeAlways:
	default:
		return model.KeepAwakeSettings{}, invalid("Choose a valid keep-awake mode")
	}
	return model.KeepAwakeSettings{
		Enabled: mode != model.KeepAwakeOff,
		Mode:    mode,
	}, nil
}

func keepAwakeSettings(ctx context.Context, q store.Queryer) (model.KeepAwakeSettings, error) {
	var raw string
	err := q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", keepAwakeSettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultKeepAwakeSettings, nil
	}
	if err != nil {
		return defaultKeepAwakeSettings, err
	}
	var parsed model.KeepAwakeSettings
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return defaultKeepAwakeSettings, nil
	}
	normalized, err := normalizeKeepAwakeSettings(parsed)
	if err != nil {
		return defaultKeepAwakeSettings, nil
	}
	return normalized, nil
}

func (a *App) setKeepAwakeStatus(active bool, reason string, onAC *bool) bool {
	var onACCopy *bool
	if onAC != nil {
		v := *onAC
		onACCopy = &v
	}
	a.keepAwakeStatusMu.Lock()
	prev := a.keepAwakeStatus
	changed := prev.active != active || prev.reason != reason ||
		(prev.onACPower == nil) != (onACCopy == nil) ||
		(prev.onACPower != nil && onACCopy != nil && *prev.onACPower != *onACCopy)
	a.keepAwakeStatus = keepAwakeRuntimeStatus{
		active:    active,
		reason:    reason,
		onACPower: onACCopy,
	}
	a.keepAwakeStatusMu.Unlock()
	return changed
}

func (a *App) enrichKeepAwakeStatus(cfg model.KeepAwakeSettings) model.KeepAwakeSettings {
	a.keepAwakeStatusMu.RLock()
	st := a.keepAwakeStatus
	a.keepAwakeStatusMu.RUnlock()
	cfg.Active = st.active
	cfg.Reason = st.reason
	if st.onACPower != nil {
		v := *st.onACPower
		cfg.OnACPower = &v
	}
	return cfg
}

func (a *App) KeepAwakeSettings(ctx context.Context) (model.KeepAwakeSettings, error) {
	cfg, err := keepAwakeSettings(ctx, a.Store.ReadDB())
	if err != nil {
		return cfg, err
	}
	return a.enrichKeepAwakeStatus(cfg), nil
}

func (a *App) SaveKeepAwakeSettings(ctx context.Context, input model.KeepAwakeSettings) (model.KeepAwakeSettings, error) {
	stored, err := normalizeKeepAwakeSettings(input)
	if err != nil {
		return model.KeepAwakeSettings{}, err
	}
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO settings(key,value) VALUES(?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, keepAwakeSettingsKey, store.JSON(stored)); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "keep-awake-settings"})
	})
	if err != nil {
		return stored, err
	}
	a.wakeKeepAwake()
	out := a.enrichKeepAwakeStatus(stored)
	switch stored.Mode {
	case model.KeepAwakeOff:
		out.Active = false
		out.Reason = ""
	case model.KeepAwakeAlways:
		out.Active = true
		out.Reason = "always"
	}
	return out, nil
}

// WakeKeepAwake nudges the background idle-sleep monitor to re-evaluate
// immediately (for example after remote pairing or power-state changes).
func (a *App) WakeKeepAwake() {
	a.wakeKeepAwake()
}

func (a *App) wakeKeepAwake() {
	if a == nil || a.keepAwakeWake == nil {
		return
	}
	select {
	case a.keepAwakeWake <- struct{}{}:
	default:
	}
}

type keepAwakeDecision struct {
	wanted   bool
	enabled  bool
	reason   string
	onAC     *bool
	useGrace bool
}

func (a *App) evaluateKeepAwake(ctx context.Context, checkPower func(context.Context) (bool, bool)) keepAwakeDecision {
	if raw := strings.TrimSpace(os.Getenv("LEVER_DISABLE_KEEP_AWAKE")); raw == "1" || strings.EqualFold(raw, "true") {
		return keepAwakeDecision{}
	}
	cfg, err := keepAwakeSettings(ctx, a.Store.ReadDB())
	if err != nil || cfg.Mode == model.KeepAwakeOff {
		return keepAwakeDecision{}
	}
	a.mu.Lock()
	activeHook := len(a.preRunActive) > 0
	activeExec := len(a.active) > 0
	closed := a.closed
	a.mu.Unlock()
	if closed {
		return keepAwakeDecision{}
	}
	if cfg.Mode == model.KeepAwakeAlways {
		return keepAwakeDecision{wanted: true, enabled: true, reason: "always"}
	}

	// Active executions, pending approvals/questions, pre-run hooks, and
	// session-bound watches hold idle sleep across all non-off modes (including battery).
	if activeHook || activeExec {
		return keepAwakeDecision{wanted: true, enabled: true, reason: "active", useGrace: true}
	}
	var hasPendingReq bool
	if err := a.Store.ReadDB().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM requests WHERE status='pending')`).Scan(&hasPendingReq); err == nil && hasPendingReq {
		return keepAwakeDecision{wanted: true, enabled: true, reason: "active", useGrace: true}
	}
	var hasWatch bool
	if err := a.Store.ReadDB().QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM automations
WHERE state='active' AND coalesce(json_extract(data,'$.sessionBound'),0)=1
  AND (coalesce(json_extract(data,'$.trigger.schedule.expiresAt'),0)=0 OR json_extract(data,'$.trigger.schedule.expiresAt') > ?)
)`, time.Now().Unix()).Scan(&hasWatch); err == nil && hasWatch {
		return keepAwakeDecision{wanted: true, enabled: true, reason: "active", useGrace: true}
	}

	// Short post-run grace window so mobile users tapping a completion or
	// guardrail push notification don't hit an immediately sleeping host.
	// Split into two index-backed EXISTS checks using runs_status_finished and
	// paused_runs with fixed-width UTC RFC3339Nano lexicographic comparison.
	runGrace := a.keepAwakeRunGrace
	if runGrace <= 0 {
		runGrace = keepAwakePostRunGrace
	}
	cutoff := time.Now().UTC().Add(-runGrace).Format("2006-01-02T15:04:05.000000000Z")
	var hasRecentRun bool
	if err := a.Store.ReadDB().QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM runs
WHERE status IN ('completed','failed','interrupted')
  AND coalesce(json_extract(data,'$.finishedAt'),'') >= ?
  AND coalesce(json_extract(data,'$.superseded'),0)=0
  AND coalesce(json_extract(data,'$.quiet'),0)=0
) OR EXISTS(
SELECT 1 FROM runs
WHERE status='paused'
  AND coalesce(json_extract(data,'$.superseded'),0)=0
  AND coalesce(json_extract(data,'$.quiet'),0)=0
  AND coalesce(json_extract(data,'$.guardrail.triggeredAt'),'') >= ?
)`, cutoff, cutoff).Scan(&hasRecentRun); err == nil && hasRecentRun {
		return keepAwakeDecision{wanted: true, enabled: true, reason: "grace"}
	}

	// Remote standby on AC power: keep the host reachable whenever remote
	// access (Hub executor, LAN listener, Lever Cloud, or standalone Relay) is
	// configured and AC power is plugged in.
	if cfg.Mode == model.KeepAwakeRemoteAC {
		var hasRemote bool
		if err := a.Store.ReadDB().QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM remote_memberships
WHERE json_extract(credential,'$.role') IN ('workstation','executor')
  AND (origin<>'' OR lan=1)
) OR EXISTS(
SELECT 1 FROM settings
WHERE key='remote_cloud_config'
  AND coalesce(json_extract(value,'$.enabled'),0)=1
  AND coalesce(json_extract(value,'$.registered'),0)=1
  AND coalesce(json_extract(value,'$.accessToken'),'')<>''
) OR EXISTS(
SELECT 1 FROM settings
WHERE key='remote_relay_config'
  AND coalesce(json_extract(value,'$.enabled'),0)=1
  AND coalesce(json_extract(value,'$.endpoint'),'')<>''
)`).Scan(&hasRemote); err == nil && hasRemote {
			onAC, known := checkPower(ctx)
			var onACPtr *bool
			if known {
				v := onAC
				onACPtr = &v
			}
			if !known || onAC {
				return keepAwakeDecision{wanted: true, enabled: true, reason: "remote_ac", onAC: onACPtr}
			}
			// Unplugged onto battery: release idle standby promptly without waiting for grace.
			return keepAwakeDecision{wanted: false, enabled: true, reason: "on_battery", onAC: onACPtr, useGrace: false}
		}
	}

	return keepAwakeDecision{wanted: false, enabled: true, useGrace: true}
}

func (a *App) runKeepAwakeLoop() {
	inhibitor := a.preventIdleSleep
	if inhibitor == nil {
		inhibitor = device.PreventIdleSleep
	}
	powerFn := a.checkACPower
	if powerFn == nil {
		powerFn = device.OnACPower
	}
	grace := a.keepAwakeGrace
	if grace <= 0 {
		grace = keepAwakeReleaseGrace
	}

	var cachedOnAC bool
	var cachedPowerKnown bool
	var cachedPowerAt time.Time
	checkPower := func(force bool) func(context.Context) (bool, bool) {
		return func(ctx context.Context) (bool, bool) {
			if !force && !cachedPowerAt.IsZero() && time.Since(cachedPowerAt) < keepAwakePowerCacheTTL {
				return cachedOnAC, cachedPowerKnown
			}
			cachedOnAC, cachedPowerKnown = powerFn(ctx)
			cachedPowerAt = time.Now()
			return cachedOnAC, cachedPowerKnown
		}
	}

	var release func()
	var releaseTimer *time.Timer
	var releaseCh <-chan time.Time
	var lastReason string
	unsupported := false
	initialized := false

	stopTimer := func() {
		if releaseTimer != nil {
			releaseTimer.Stop()
			releaseTimer = nil
		}
		releaseCh = nil
	}
	drop := func() {
		stopTimer()
		if release != nil {
			release()
			release = nil
		}
	}
	defer func() {
		drop()
		a.setKeepAwakeStatus(false, "", nil)
	}()

	publishStatus := func(active bool, reason string, onAC *bool) {
		changed := a.setKeepAwakeStatus(active, reason, onAC)
		if changed && initialized && a.ctx.Err() == nil {
			_ = a.Store.Write(a.ctx, func(tx *sql.Tx) error {
				return store.Event(tx, model.Event{Type: "keep-awake-settings"})
			})
		}
	}

	reconcile := func(forcePower bool) {
		if unsupported {
			publishStatus(false, "", nil)
			return
		}
		dec := a.evaluateKeepAwake(a.ctx, checkPower(forcePower))
		if !dec.enabled {
			drop()
			lastReason = ""
			publishStatus(false, "", dec.onAC)
			return
		}
		if dec.wanted {
			stopTimer()
			if release == nil {
				cancel, err := inhibitor(a.ctx)
				if err != nil {
					if errors.Is(err, errors.ErrUnsupported) {
						unsupported = true
						lastReason = ""
						publishStatus(false, "", dec.onAC)
						return
					}
					slog.Warn("start automatic keep-awake", "error", err)
					lastReason = ""
					publishStatus(false, "", dec.onAC)
					return
				}
				release = cancel
			}
			lastReason = dec.reason
			publishStatus(true, dec.reason, dec.onAC)
			return
		}
		if release != nil {
			if !dec.useGrace || lastReason != "active" {
				drop()
				lastReason = ""
				publishStatus(false, dec.reason, dec.onAC)
				return
			}
			if releaseTimer == nil {
				releaseTimer = time.NewTimer(grace)
				releaseCh = releaseTimer.C
			}
			publishStatus(true, "grace", dec.onAC)
			return
		}
		lastReason = ""
		publishStatus(false, dec.reason, dec.onAC)
	}

	reconcile(true)
	initialized = true

	storeChanged, unsubStore := a.Store.Subscribe()
	defer unsubStore()

	var debounceTimer *time.Timer
	var debounceCh <-chan time.Time
	defer func() {
		if debounceTimer != nil {
			debounceTimer.Stop()
		}
	}()

	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-a.keepAwakeWake:
			reconcile(true)
		case <-storeChanged:
			if debounceTimer == nil {
				debounceTimer = time.NewTimer(250 * time.Millisecond)
				debounceCh = debounceTimer.C
			}
		case <-debounceCh:
			debounceTimer = nil
			debounceCh = nil
			reconcile(false)
		case <-tick.C:
			reconcile(true)
		case <-releaseCh:
			releaseTimer = nil
			releaseCh = nil
			dec := a.evaluateKeepAwake(a.ctx, checkPower(false))
			if !dec.wanted {
				drop()
				lastReason = ""
				publishStatus(false, dec.reason, dec.onAC)
			} else {
				lastReason = dec.reason
				publishStatus(true, dec.reason, dec.onAC)
			}
		}
	}
}
