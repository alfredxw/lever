package hub

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"lever/internal/pushclient"
	p "lever/internal/remoteproto"
)

type activityState = pushclient.ActivityState

var hostDisconnectLiveGrace = 45 * time.Second

func (h *Hub) liveActivity(w http.ResponseWriter, r *http.Request, a principal) error {
	if a.device == "" || a.role != p.Controller {
		return denied
	}
	var in p.LiveActivityRegistration
	if err := read(r, &in); err != nil {
		return err
	}
	if r.Method == http.MethodDelete {
		if len(in.ActivityID) > 128 {
			return invalid("invalid activity")
		}
		var err error
		if in.ActivityID != "" {
			_, err = h.db.ExecContext(r.Context(), "DELETE FROM live_activities WHERE space=? AND recipient=? AND activity=?", a.space, a.device, in.ActivityID)
		} else {
			_, err = h.db.ExecContext(r.Context(), "DELETE FROM live_activities WHERE space=? AND recipient=?", a.space, a.device)
		}
		if err != nil {
			return err
		}
		return send(w, true)
	}
	if in.ActivityID == "" || len(in.ActivityID) > 128 {
		return invalid("invalid activity")
	}
	token, err := hex.DecodeString(in.Token)
	if err != nil || len(token) < 16 || len(token) > 256 || len(in.DeviceID) > 128 || len(in.RunID) > 128 || len(in.SessionID) > 128 {
		return invalid("invalid live activity registration")
	}
	apnsEnv, ok := pushclient.NormalizeAPNsEnvironment(in.Environment)
	if !ok {
		return invalid("invalid APNs environment")
	}
	if !h.push.Available("ios") {
		return problem{503, trLocale(reqLocale(r), "Hub 尚未配置 APNs", "APNs is not configured on Hub")}
	}
	var base activityState
	if in.State != nil {
		cand := activityState{
			Phase:          in.State.Phase,
			RunningCount:   in.State.RunningCount,
			WaitingCount:   in.State.WaitingCount,
			CompletedCount: in.State.CompletedCount,
			FailedCount:    in.State.FailedCount,
			StartedAt:      in.State.StartedAt,
		}
		if cand.Valid() {
			base = cand
		}
	}
	now := time.Now().Unix()
	err = write(h.db, func(tx *sql.Tx) error {
		var ok bool
		if err := tx.QueryRowContext(r.Context(), `SELECT EXISTS(
			SELECT 1 FROM devices WHERE space_id=? AND id=? AND platform='ios' AND token=? AND revoked=0
		)`, a.space, a.device, a.token).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return denied
		}
		if _, err := tx.ExecContext(r.Context(), `INSERT INTO live_activity_devices(space_id,device_id,platform,apns_env) VALUES(?,?,'ios',?)
			ON CONFLICT(space_id,device_id) DO UPDATE SET
			apns_env=CASE WHEN excluded.apns_env<>'' THEN excluded.apns_env ELSE live_activity_devices.apns_env END`, a.space, a.device, apnsEnv); err != nil {
			return err
		}
		effectiveEnv := apnsEnv
		if effectiveEnv == "" {
			_ = tx.QueryRowContext(r.Context(), `SELECT coalesce(nullif(d.apns_env,''), coalesce(p.apns_env,''))
				FROM live_activity_devices d
				LEFT JOIN push_devices p ON (p.space_id,p.device_id)=(d.space_id,d.device_id)
				WHERE d.space_id=? AND d.device_id=?`, a.space, a.device).Scan(&effectiveEnv)
		}
		if _, err := tx.ExecContext(r.Context(), `INSERT INTO live_activities(
			space,recipient,activity,host,session,run,token,apns_env,expires,lifecycle,phase,running_count,waiting_count,completed_count,failed_count,started_at,created_at,dismiss_at,last_apns_ts,alert_pending,due,attempts,revision
		) VALUES(?,?,?,?,?,?,?,?,?,'active',?,?,?,?,?,?,?,0,0,0,0,0,1)
		ON CONFLICT(space,recipient) DO UPDATE SET
			activity=excluded.activity,
			host=excluded.host,
			session=excluded.session,
			run=excluded.run,
			token=excluded.token,
			apns_env=CASE WHEN excluded.apns_env<>'' THEN excluded.apns_env WHEN token=excluded.token THEN apns_env ELSE '' END,
			expires=excluded.expires,
			lifecycle=CASE WHEN activity=excluded.activity THEN lifecycle ELSE 'active' END,
			phase=CASE WHEN activity=excluded.activity THEN phase ELSE excluded.phase END,
			running_count=CASE WHEN activity=excluded.activity THEN running_count ELSE excluded.running_count END,
			waiting_count=CASE WHEN activity=excluded.activity THEN waiting_count ELSE excluded.waiting_count END,
			completed_count=CASE WHEN activity=excluded.activity THEN completed_count ELSE excluded.completed_count END,
			failed_count=CASE WHEN activity=excluded.activity THEN failed_count ELSE excluded.failed_count END,
			started_at=CASE WHEN activity=excluded.activity THEN started_at ELSE excluded.started_at END,
			created_at=CASE WHEN activity=excluded.activity AND created_at>0 THEN created_at ELSE excluded.created_at END,
			dismiss_at=CASE WHEN activity=excluded.activity THEN dismiss_at ELSE 0 END,
			last_apns_ts=CASE WHEN activity=excluded.activity THEN last_apns_ts ELSE 0 END,
			alert_pending=CASE WHEN activity=excluded.activity THEN alert_pending ELSE 0 END,
			revision=revision+1,
			due=CASE WHEN activity=excluded.activity THEN due ELSE 0 END`,
			a.space, a.device, in.ActivityID, in.DeviceID, in.SessionID, in.RunID, in.Token, effectiveEnv, now+8*3600,
			base.Phase, base.RunningCount, base.WaitingCount, base.CompletedCount, base.FailedCount, base.StartedAt, now); err != nil {
			return err
		}
		return syncUserLiveActivities(tx, a.space, a.user)
	})
	if err != nil {
		return err
	}
	return send(w, true)
}

func (h *Hub) liveActivityStart(w http.ResponseWriter, r *http.Request, a principal) error {
	if a.device == "" || a.role != p.Controller {
		return denied
	}
	if r.Method == http.MethodDelete {
		_, err := h.db.ExecContext(r.Context(), `UPDATE live_activity_devices SET start_token='',last_start_sent=0,start_retry_after=0 WHERE space_id=? AND device_id=?`, a.space, a.device)
		if err != nil {
			return err
		}
		_, _ = h.db.ExecContext(r.Context(), `UPDATE push_devices SET live_start_token='',last_start_sent=0 WHERE space_id=? AND device_id=?`, a.space, a.device)
		return send(w, true)
	}
	var in p.LiveActivityStartRegistration
	if err := read(r, &in); err != nil {
		return err
	}
	token, err := hex.DecodeString(in.Token)
	if err != nil || len(token) < 16 || len(token) > 256 {
		return invalid("invalid live activity start token")
	}
	apnsEnv, ok := pushclient.NormalizeAPNsEnvironment(in.Environment)
	if !ok {
		return invalid("invalid APNs environment")
	}
	if !h.push.Available("ios") {
		return problem{503, trLocale(reqLocale(r), "Hub 尚未配置 APNs", "APNs is not configured on Hub")}
	}
	err = write(h.db, func(tx *sql.Tx) error {
		var ok bool
		if err := tx.QueryRowContext(r.Context(), `SELECT EXISTS(
			SELECT 1 FROM devices WHERE space_id=? AND id=? AND platform='ios' AND token=? AND revoked=0
		)`, a.space, a.device, a.token).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return denied
		}
		effectiveEnv := apnsEnv
		if effectiveEnv == "" {
			_ = tx.QueryRowContext(r.Context(), `SELECT apns_env FROM push_devices WHERE space_id=? AND device_id=?`, a.space, a.device).Scan(&effectiveEnv)
		}
		_, err := tx.ExecContext(r.Context(), `INSERT INTO live_activity_devices(space_id,device_id,platform,start_token,apns_env,last_start_sent,start_retry_after)
			VALUES(?,?,'ios',?,?,0,0)
			ON CONFLICT(space_id,device_id) DO UPDATE SET
			start_token=excluded.start_token,
			apns_env=CASE WHEN excluded.apns_env<>'' THEN excluded.apns_env WHEN start_token=excluded.start_token THEN live_activity_devices.apns_env ELSE '' END,
			last_start_sent=CASE WHEN start_token=excluded.start_token THEN last_start_sent ELSE 0 END,
			start_retry_after=0`,
			a.space, a.device, in.Token, effectiveEnv)
		if err != nil {
			return err
		}
		_, _ = tx.ExecContext(r.Context(), `UPDATE push_devices SET live_start_token=?,last_start_sent=0 WHERE space_id=? AND device_id=?`, in.Token, a.space, a.device)
		return nil
	})
	if err != nil {
		return err
	}
	return send(w, true)
}

func (h *Hub) cancelHostDisconnectTimer(k deviceKey) {
	h.mu.Lock()
	if t := h.disconnectTimers[k]; t != nil {
		t.Stop()
		delete(h.disconnectTimers, k)
	}
	h.mu.Unlock()
}

func (h *Hub) scheduleHostLiveRunsExpiry(k deviceKey, user string) {
	grace := hostDisconnectLiveGrace
	if grace <= 0 {
		h.clearHostActiveLiveRuns(k, user)
		return
	}
	h.mu.Lock()
	if old := h.disconnectTimers[k]; old != nil {
		old.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(grace, func() {
		h.mu.Lock()
		if h.disconnectTimers[k] == timer {
			delete(h.disconnectTimers, k)
		}
		stillOffline := h.links[k] == nil
		h.mu.Unlock()
		if stillOffline {
			h.clearHostActiveLiveRuns(k, user)
		}
	})
	h.disconnectTimers[k] = timer
	h.mu.Unlock()
}

func (h *Hub) clearHostActiveLiveRuns(k deviceKey, user string) {
	_ = write(h.db, func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM hub_live_runs WHERE space_id=? AND host_id=? AND phase IN ('running','waitingUser')`, k.space, k.device)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		return syncUserLiveActivities(tx, k.space, user)
	})
}

func parseRunStartedAt(createdAt string, fallback int64) int64 {
	if createdAt == "" {
		return fallback
	}
	if t, err := time.Parse(time.RFC3339Nano, createdAt); err == nil && t.Unix() > 0 {
		return t.Unix()
	}
	if t, err := time.Parse(time.RFC3339, createdAt); err == nil && t.Unix() > 0 {
		return t.Unix()
	}
	return fallback
}

func runLivePhase(r p.Record) (string, int) {
	if r.Private || r.Superseded || r.Kind != "run" || r.ID == "" {
		return "", 0
	}
	switch r.Status {
	case "starting", "running", "cancelling":
		if r.PendingCount > 0 {
			return "waitingUser", r.PendingCount
		}
		return "running", 0
	case "waiting_user", "paused":
		return "waitingUser", max(1, r.PendingCount)
	case "completed":
		return "completed", 0
	case "failed", "interrupted", "cancelled":
		return "failed", 0
	default:
		return "", 0
	}
}

// replaceHostLiveRuns performs authoritative full-set reconciliation for a
// Host's active and recently finished runs received over the unified tunnel control stream.
func replaceHostLiveRuns(tx *sql.Tx, space, host, user string, items []p.LiveRunItem) error {
	now := time.Now().Unix()
	activeSet := make(map[string]p.LiveRunItem)
	var terminals []p.LiveRunItem
	for _, it := range items {
		if it.RunID == "" || len(it.RunID) > 160 || len(it.SessionID) > 160 {
			continue
		}
		switch it.Phase {
		case "running", "waitingUser":
			if it.StartedAt <= 0 {
				it.StartedAt = now
			}
			if it.Phase == "waitingUser" && it.Pending <= 0 {
				it.Pending = 1
			}
			activeSet[it.RunID] = it
		case "completed", "failed":
			if it.FinishedAt <= 0 {
				it.FinishedAt = now
			}
			if it.FinishedAt >= now-180 {
				terminals = append(terminals, it)
			}
		}
	}

	// Remove any active rows for this host that are no longer active.
	rows, err := tx.Query(`SELECT run_id FROM hub_live_runs WHERE space_id=? AND host_id=? AND phase IN ('running','waitingUser')`, space, host)
	if err != nil {
		return err
	}
	var staleIDs []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		if _, keep := activeSet[id]; !keep {
			staleIDs = append(staleIDs, id)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range staleIDs {
		if _, err = tx.Exec(`DELETE FROM hub_live_runs WHERE space_id=? AND host_id=? AND run_id=?`, space, host, id); err != nil {
			return err
		}
	}

	for _, it := range activeSet {
		if _, err = tx.Exec(`INSERT INTO hub_live_runs(space_id,host_id,run_id,session_id,phase,pending,started_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?)
			ON CONFLICT(space_id,host_id,run_id) DO UPDATE SET
			session_id=CASE WHEN excluded.session_id!='' THEN excluded.session_id ELSE session_id END,
			phase=excluded.phase,pending=excluded.pending,
			started_at=CASE WHEN started_at>0 THEN started_at ELSE excluded.started_at END,
			updated_at=excluded.updated_at`,
			space, host, it.RunID, it.SessionID, it.Phase, it.Pending, it.StartedAt, now); err != nil {
			return err
		}
	}

	for _, it := range terminals {
		if _, keepActive := activeSet[it.RunID]; keepActive {
			continue
		}
		startedAt := it.StartedAt
		if startedAt <= 0 {
			startedAt = it.FinishedAt
		}
		if _, err = tx.Exec(`INSERT INTO hub_live_runs(space_id,host_id,run_id,session_id,phase,pending,started_at,updated_at)
			VALUES(?,?,?,?,?,0,?,?)
			ON CONFLICT(space_id,host_id,run_id) DO UPDATE SET
			session_id=CASE WHEN excluded.session_id!='' THEN excluded.session_id ELSE session_id END,
			phase=excluded.phase,pending=0,updated_at=max(updated_at,excluded.updated_at)`,
			space, host, it.RunID, it.SessionID, it.Phase, startedAt, it.FinishedAt); err != nil {
			return err
		}
	}

	return syncUserLiveActivities(tx, space, user)
}

func recordLiveRun(tx *sql.Tx, space, host string, r p.Record) error {
	if r.Kind == "run" && r.ID != "" && r.Superseded {
		_, err := tx.Exec(`DELETE FROM hub_live_runs WHERE space_id=? AND host_id=? AND run_id=? AND phase IN ('running','waitingUser')`, space, host, r.ID)
		return err
	}
	phase, pending := runLivePhase(r)
	if phase == "" {
		return nil
	}
	now := time.Now().Unix()
	startedAt := parseRunStartedAt(r.CreatedAt, now)
	if phase == "running" || phase == "waitingUser" {
		_, err := tx.Exec(`INSERT INTO hub_live_runs(space_id,host_id,run_id,session_id,phase,pending,started_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?)
			ON CONFLICT(space_id,host_id,run_id) DO UPDATE SET
			session_id=CASE WHEN excluded.session_id!='' THEN excluded.session_id ELSE session_id END,
			phase=excluded.phase,pending=excluded.pending,
			started_at=CASE WHEN started_at>0 THEN started_at ELSE excluded.started_at END,
			updated_at=excluded.updated_at`,
			space, host, r.ID, r.SessionID, phase, pending, startedAt, now)
		return err
	}
	res, err := tx.Exec(`UPDATE hub_live_runs SET phase=?,pending=0,updated_at=?
		WHERE space_id=? AND host_id=? AND run_id=? AND phase IN ('running','waitingUser')`,
		phase, now, space, host, r.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var bound bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM live_activities WHERE space=? AND host=? AND run=? AND expires>?)`, space, host, r.ID, now).Scan(&bound); err != nil {
		return err
	}
	if bound {
		_, err = tx.Exec(`INSERT INTO hub_live_runs(space_id,host_id,run_id,session_id,phase,pending,started_at,updated_at)
			VALUES(?,?,?,?,?,0,?,?)
			ON CONFLICT(space_id,host_id,run_id) DO UPDATE SET phase=excluded.phase,pending=0,updated_at=excluded.updated_at`,
			space, host, r.ID, r.SessionID, phase, startedAt, now)
		return err
	}
	return nil
}

func computeUserActivityState(q interface {
	QueryRow(string, ...any) *sql.Row
}, space, user string, minTerminalAt int64) (activityState, error) {
	var state activityState
	var earliest int64
	err := q.QueryRow(`SELECT
		coalesce(sum(CASE WHEN r.phase='running' THEN 1 ELSE 0 END), 0),
		coalesce(sum(CASE WHEN r.phase='waitingUser' THEN 1 ELSE 0 END), 0),
		coalesce(sum(CASE WHEN r.phase='completed' AND r.updated_at>=? THEN 1 ELSE 0 END), 0),
		coalesce(sum(CASE WHEN r.phase='failed' AND r.updated_at>=? THEN 1 ELSE 0 END), 0),
		coalesce(min(CASE WHEN r.phase IN ('running','waitingUser') AND r.started_at>0 THEN r.started_at END), 0)
		FROM hub_live_runs r JOIN devices h ON (h.space_id,h.id)=(r.space_id,r.host_id)
		WHERE r.space_id=? AND h.user_id=? AND h.revoked=0`,
		minTerminalAt, minTerminalAt, space, user).Scan(&state.RunningCount, &state.WaitingCount, &state.CompletedCount, &state.FailedCount, &earliest)
	if err != nil {
		return state, err
	}
	state.StartedAt = earliest
	switch {
	case state.WaitingCount > 0:
		state.Phase = "waitingUser"
	case state.RunningCount > 0:
		state.Phase = "running"
	case state.FailedCount > 0:
		state.Phase = "failed"
	case state.CompletedCount > 0:
		state.Phase = "completed"
	}
	return state, nil
}

func syncUserLiveActivities(tx *sql.Tx, space, user string) error {
	now := time.Now().Unix()
	if _, err := tx.Exec(`DELETE FROM hub_live_runs WHERE space_id=? AND (
		(phase IN ('completed','failed') AND updated_at<?) OR
		(phase IN ('running','waitingUser') AND updated_at<?))`, space, now-180, now-8*3600); err != nil {
		return err
	}
	globalState, err := computeUserActivityState(tx, space, user, now-180)
	if err != nil {
		return err
	}
	if globalState.RunningCount == 0 && globalState.WaitingCount == 0 {
		// Active wave finished: allow immediate Push-to-Start on the next wave.
		if _, err := tx.Exec(`UPDATE live_activity_devices SET last_start_sent=0,start_retry_after=0
			WHERE space_id=? AND device_id IN (SELECT id FROM devices WHERE space_id=? AND user_id=? AND role='controller')`,
			space, space, user); err != nil {
			return err
		}
	}

	var desktopActiveUntil int64
	_ = tx.QueryRow(`SELECT coalesce(max(desktop_active_until),0) FROM devices
		WHERE space_id=? AND user_id=? AND role!='controller' AND revoked=0`, space, user).Scan(&desktopActiveUntil)
	desktopActive := desktopActiveUntil > now

	rows, err := tx.Query(`SELECT l.recipient,l.lifecycle,l.phase,l.running_count,l.waiting_count,l.completed_count,l.failed_count,l.created_at,
		coalesce(d.mode,'always'),
		CASE WHEN p.device_id IS NOT NULL THEN 1 ELSE 0 END,
		coalesce(p.silence_when_desktop_active,1),
		coalesce(p.notify_requests,1),
		coalesce(p.notify_results,1),
		coalesce(p.notify_failures,1)
		FROM live_activities l
		JOIN devices c ON (c.space_id,c.id)=(l.space,l.recipient)
		LEFT JOIN live_activity_devices d ON (d.space_id,d.device_id)=(l.space,l.recipient)
		LEFT JOIN push_devices p ON (p.space_id,p.device_id)=(l.space,l.recipient)
		WHERE l.space=? AND c.user_id=? AND c.revoked=0 AND l.expires>?`,
		space, user, now)
	if err != nil {
		return err
	}
	type target struct {
		recipient, lifecycle, oldPhase, mode     string
		oldRun, oldWait, oldCompleted, oldFailed int
		createdAt                                int64
		hasAlertPush, alertSilence               bool
		notifyReq, notifyRes, notifyFail         bool
	}
	var targets []target
	for rows.Next() {
		var t target
		var hasPush, alertSil, nReq, nRes, nFail int
		if err = rows.Scan(&t.recipient, &t.lifecycle, &t.oldPhase, &t.oldRun, &t.oldWait, &t.oldCompleted, &t.oldFailed, &t.createdAt,
			&t.mode, &hasPush, &alertSil, &nReq, &nRes, &nFail); err != nil {
			rows.Close()
			return err
		}
		t.hasAlertPush = hasPush != 0
		t.alertSilence = alertSil != 0
		t.notifyReq = nReq != 0
		t.notifyRes = nRes != 0
		t.notifyFail = nFail != 0
		targets = append(targets, t)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}

	for _, t := range targets {
		regularWillAlert := func(kind string) bool {
			if !t.hasAlertPush {
				return false
			}
			if t.alertSilence && desktopActive {
				return false
			}
			switch kind {
			case "request":
				return t.notifyReq
			case "result":
				return t.notifyRes
			case "failure":
				return t.notifyFail
			default:
				return false
			}
		}

		if t.mode == "off" {
			if t.lifecycle != "ending" {
				endPhase := t.oldPhase
				if endPhase == "" || (endPhase != "completed" && endPhase != "failed") {
					endPhase = "completed"
				}
				if _, err = tx.Exec(`UPDATE live_activities SET lifecycle='ending',phase=?,running_count=0,waiting_count=0,completed_count=?,dismiss_at=0,alert_pending=0,revision=revision+1,due=?,attempts=0
					WHERE space=? AND recipient=?`,
					endPhase, max(1, t.oldCompleted), now, space, t.recipient); err != nil {
					return err
				}
			}
			continue
		}

		minTerminal := now - 180
		if t.createdAt > 0 && t.createdAt-15 > minTerminal {
			minTerminal = t.createdAt - 15
		}
		next := globalState
		if minTerminal != now-180 {
			next, err = computeUserActivityState(tx, space, user, minTerminal)
			if err != nil {
				return err
			}
		}

		if next.Phase == "" {
			// No active or recent terminal runs: dismiss stale active activity cleanly.
			if t.lifecycle == "active" {
				if _, err = tx.Exec(`UPDATE live_activities SET lifecycle='ending',phase='completed',running_count=0,waiting_count=0,completed_count=?,failed_count=0,dismiss_at=0,alert_pending=0,revision=revision+1,due=?,attempts=0
					WHERE space=? AND recipient=?`,
					max(1, t.oldCompleted), now, space, t.recipient); err != nil {
					return err
				}
			}
			continue
		}

		if next.Phase == "running" || next.Phase == "waitingUser" {
			if t.mode == "attention" && next.Phase == "running" {
				if t.oldPhase == "waitingUser" && t.lifecycle != "ending" {
					// Attention resolved while background tasks continue; dismiss quietly.
					if _, err = tx.Exec(`UPDATE live_activities SET lifecycle='ending',phase='completed',running_count=0,waiting_count=0,completed_count=?,failed_count=0,dismiss_at=0,alert_pending=0,revision=revision+1,due=?,attempts=0
						WHERE space=? AND recipient=?`,
						max(1, next.CompletedCount), now, space, t.recipient); err != nil {
						return err
					}
				}
				continue
			}
			if t.lifecycle == "active" && t.oldPhase == next.Phase && t.oldRun == next.RunningCount && t.oldWait == next.WaitingCount &&
				t.oldCompleted == next.CompletedCount && t.oldFailed == next.FailedCount {
				continue
			}
			needAlert := next.Phase == "waitingUser" && (t.oldPhase != "waitingUser" || next.WaitingCount > t.oldWait) && !regularWillAlert("request")
			if _, err = tx.Exec(`UPDATE live_activities SET lifecycle='active',phase=?,running_count=?,waiting_count=?,completed_count=?,failed_count=?,started_at=?,dismiss_at=0,alert_pending=?,revision=revision+1,due=?,attempts=0
				WHERE space=? AND recipient=?`,
				next.Phase, next.RunningCount, next.WaitingCount, next.CompletedCount, next.FailedCount, next.StartedAt, boolToInt(needAlert), now, space, t.recipient); err != nil {
				return err
			}
			continue
		}

		// Terminal state ("completed" or "failed"): two-phase completion!
		// Phase 1 sends event:"update" (+ optional alert) and holds for 90s;
		// Phase 2 promotes to lifecycle='ending' and sends silent event:"end".
		if t.lifecycle == "ending" {
			continue
		}
		if t.lifecycle == "finishing" {
			if t.oldPhase == next.Phase && t.oldCompleted == next.CompletedCount && t.oldFailed == next.FailedCount {
				continue
			}
			kind := "result"
			if next.Phase == "failed" {
				kind = "failure"
			}
			needAlert := !regularWillAlert(kind)
			if _, err = tx.Exec(`UPDATE live_activities SET phase=?,running_count=0,waiting_count=0,completed_count=?,failed_count=?,started_at=0,dismiss_at=?,alert_pending=?,revision=revision+1,due=?,attempts=0
				WHERE space=? AND recipient=?`,
				next.Phase, next.CompletedCount, next.FailedCount, now+pushclient.FinishingHoldSeconds, boolToInt(needAlert), now, space, t.recipient); err != nil {
				return err
			}
			continue
		}

		// Transition active -> finishing.
		kind := "result"
		if next.Phase == "failed" {
			kind = "failure"
		}
		needAlert := !regularWillAlert(kind)
		if _, err = tx.Exec(`UPDATE live_activities SET lifecycle='finishing',phase=?,running_count=0,waiting_count=0,completed_count=?,failed_count=?,started_at=0,dismiss_at=?,alert_pending=?,revision=revision+1,due=?,attempts=0
			WHERE space=? AND recipient=?`,
			next.Phase, next.CompletedCount, next.FailedCount, now+pushclient.FinishingHoldSeconds, boolToInt(needAlert), now, space, t.recipient); err != nil {
			return err
		}
	}
	return nil
}

// queueLiveActivity records a single run change and reconciles all Live
// Activities for the host owner.
func queueLiveActivity(tx *sql.Tx, space, host, _ string, r p.Record) error {
	if err := recordLiveRun(tx, space, host, r); err != nil {
		return err
	}
	var user string
	if err := tx.QueryRow("SELECT user_id FROM devices WHERE space_id=? AND id=? AND revoked=0", space, host).Scan(&user); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	return syncUserLiveActivities(tx, space, user)
}

func (h *Hub) deliverLiveActivity(ctx context.Context) (bool, error) {
	now := time.Now().Unix()
	if _, err := h.db.ExecContext(ctx, "DELETE FROM live_activities WHERE expires<=?", now); err != nil {
		return false, err
	}
	// Promote expired finishing activities to silent end.
	if _, err := h.db.ExecContext(ctx, `UPDATE live_activities
		SET lifecycle='ending',dismiss_at=0,alert_pending=0,due=?,attempts=0,revision=revision+1
		WHERE lifecycle='finishing' AND due=0 AND dismiss_at>0 AND dismiss_at<=?`, now, now); err != nil {
		return false, err
	}
	if sent, err := h.deliverLiveActivityUpdate(ctx, now); sent || err != nil {
		return sent, err
	}
	return h.deliverLiveActivityStart(ctx, now)
}

func (h *Hub) deliverLiveActivityUpdate(ctx context.Context, now int64) (bool, error) {
	if !h.push.Available("ios") {
		return false, nil
	}
	var space, recipient, token, apnsEnv, locale, lifecycle string
	var revision, attempts int
	var activeUntil, lastAPNsTS int64
	var visible, alertPending bool
	var state activityState
	err := h.db.QueryRowContext(ctx, `SELECT l.space,l.recipient,l.token,
		coalesce(nullif(l.apns_env,''), coalesce(nullif(d.apns_env,''), coalesce(p.apns_env,''))),
		coalesce(nullif(d.locale,''), coalesce(p.locale,'')),
		l.lifecycle,l.revision,l.attempts,l.last_apns_ts,l.alert_pending,
		l.phase,l.running_count,l.waiting_count,l.completed_count,l.failed_count,l.started_at,
		CASE WHEN coalesce(d.silence,0)!=0 THEN coalesce((
			SELECT max(h.desktop_active_until) FROM devices h
			WHERE h.space_id=l.space AND h.user_id=c.user_id AND h.role!='controller' AND h.revoked=0
		), 0) ELSE 0 END,
		c.revoked=0 AND (coalesce(d.mode,'always')!='off' OR l.lifecycle='ending') AND EXISTS(
			SELECT 1 FROM devices h WHERE h.space_id=l.space AND h.user_id=c.user_id AND h.role!='controller' AND h.revoked=0
		)
		FROM live_activities l
		JOIN devices c ON (c.space_id,c.id)=(l.space,l.recipient)
		LEFT JOIN live_activity_devices d ON (d.space_id,d.device_id)=(l.space,l.recipient)
		LEFT JOIN push_devices p ON (p.space_id,p.device_id)=(l.space,l.recipient)
		WHERE l.due>0 AND l.due<=?1 AND l.phase!='' ORDER BY l.due LIMIT 1`, now).Scan(
		&space, &recipient, &token, &apnsEnv, &locale, &lifecycle, &revision, &attempts, &lastAPNsTS, &alertPending,
		&state.Phase, &state.RunningCount, &state.WaitingCount, &state.CompletedCount, &state.FailedCount, &state.StartedAt,
		&activeUntil, &visible)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	due, sentAt, nextAPNsTS := int64(0), int64(0), lastAPNsTS
	resolvedEnv := apnsEnv
	remove := !visible
	if visible && activeUntil > now && lifecycle != "ending" {
		due = activeUntil
	} else if visible {
		apnsTS := max(now, lastAPNsTS+1)
		delivery := pushclient.ActivityDelivery{
			State:       state,
			Timestamp:   apnsTS,
			Space:       "hub",
			Environment: apnsEnv,
			Locale:      locale,
		}
		switch lifecycle {
		case "ending":
			delivery.Event = pushclient.EventEnd
			delivery.DismissalDate = now
		case "finishing":
			delivery.Event = pushclient.EventUpdate
			delivery.StaleDate = now + int64(pushclient.FinishingStaleDuration.Seconds())
			delivery.Alert = alertPending
		default:
			delivery.Event = pushclient.EventUpdate
			delivery.StaleDate = now + int64(pushclient.ActiveStaleDuration.Seconds())
			delivery.Alert = alertPending
		}
		timeout, cancel := context.WithTimeout(ctx, 12*time.Second)
		gotEnv, sendErr := h.push.SendActivity(timeout, token, delivery)
		cancel()
		err = sendErr
		if errors.Is(err, pushclient.ErrInvalidPushToken) {
			remove = true
		} else if err != nil {
			due = now + int64(min(300, 5<<min(attempts, 6)))
		} else {
			sentAt = now
			nextAPNsTS = apnsTS
			if gotEnv != "" {
				resolvedEnv = gotEnv
			}
			remove = lifecycle == "ending"
		}
	}
	if sentAt > 0 && resolvedEnv != "" && resolvedEnv != apnsEnv {
		_, _ = h.db.ExecContext(ctx, "UPDATE live_activity_devices SET apns_env=? WHERE space_id=? AND device_id=?", resolvedEnv, space, recipient)
	}
	if remove {
		_, err = h.db.ExecContext(ctx, "DELETE FROM live_activities WHERE space=? AND recipient=? AND token=? AND revision=?", space, recipient, token, revision)
	} else {
		clearAlert := 0
		if sentAt == 0 && alertPending {
			clearAlert = 1
		}
		_, err = h.db.ExecContext(ctx, `UPDATE live_activities
			SET due=?,last_sent=max(last_sent,?),last_apns_ts=max(last_apns_ts,?),alert_pending=?,
			apns_env=CASE WHEN ?<>'' THEN ? ELSE apns_env END,
			attempts=CASE WHEN ?>0 THEN 0 ELSE attempts+1 END
			WHERE space=? AND recipient=? AND token=? AND revision=?`,
			due, sentAt, nextAPNsTS, clearAlert, resolvedEnv, resolvedEnv, sentAt, space, recipient, token, revision)
	}
	return true, err
}

func (h *Hub) deliverLiveActivityStart(ctx context.Context, now int64) (bool, error) {
	if !h.push.Available("ios") {
		return false, nil
	}
	var space, recipient, user, startToken, apnsEnv, locale, mode string
	var activeUntil int64
	err := h.db.QueryRowContext(ctx, `SELECT d.space_id,d.device_id,c.user_id,d.start_token,
		coalesce(nullif(d.apns_env,''), coalesce(p.apns_env,'')),
		coalesce(nullif(d.locale,''), coalesce(p.locale,'')),
		d.mode,
		CASE WHEN d.silence!=0 THEN coalesce((
			SELECT max(h.desktop_active_until) FROM devices h
			WHERE h.space_id=d.space_id AND h.user_id=c.user_id AND h.role!='controller' AND h.revoked=0
		), 0) ELSE 0 END
		FROM live_activity_devices d
		JOIN devices c ON (c.space_id,c.id)=(d.space_id,d.device_id)
		LEFT JOIN push_devices p ON (p.space_id,p.device_id)=(d.space_id,d.device_id)
		WHERE d.platform='ios' AND d.start_token!='' AND d.mode IN ('always','attention')
		AND d.last_start_sent=0 AND d.start_retry_after<=?1 AND c.revoked=0
		AND NOT EXISTS(SELECT 1 FROM live_activities l WHERE l.space=d.space_id AND l.recipient=d.device_id AND l.expires>?1)
		AND EXISTS(
			SELECT 1 FROM hub_live_runs r JOIN devices h ON (h.space_id,h.id)=(r.space_id,r.host_id)
			WHERE r.space_id=d.space_id AND h.user_id=c.user_id AND h.revoked=0
			AND ((d.mode='always' AND r.phase IN ('running','waitingUser'))
			     OR (d.mode='attention' AND r.phase='waitingUser'))
		)
		ORDER BY d.start_retry_after ASC LIMIT 1`, now).Scan(&space, &recipient, &user, &startToken, &apnsEnv, &locale, &mode, &activeUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if activeUntil > now {
		return false, nil
	}
	state, err := computeUserActivityState(h.db, space, user, now-180)
	if err != nil {
		return false, err
	}
	if state.Ended() || state.Phase == "" || (mode == "attention" && state.WaitingCount == 0) {
		return false, nil
	}
	timeout, cancel := context.WithTimeout(ctx, 12*time.Second)
	resolvedEnv, err := h.push.SendActivity(timeout, startToken, pushclient.ActivityDelivery{
		Event:       pushclient.EventStart,
		State:       state,
		Timestamp:   now,
		StaleDate:   now + int64(pushclient.ActiveStaleDuration.Seconds()),
		Space:       "hub",
		Environment: apnsEnv,
		Locale:      locale,
		Alert:       true,
	})
	cancel()
	if errors.Is(err, pushclient.ErrInvalidPushToken) {
		_, err = h.db.ExecContext(ctx, "UPDATE live_activity_devices SET start_token='',last_start_sent=0,start_retry_after=0 WHERE space_id=? AND device_id=? AND start_token=?", space, recipient, startToken)
		return true, err
	}
	if err != nil {
		// Transient failure: retry in 15s without burning the active wave.
		_, _ = h.db.ExecContext(ctx, "UPDATE live_activity_devices SET start_retry_after=? WHERE space_id=? AND device_id=?", now+15, space, recipient)
		return false, err
	}
	_, err = h.db.ExecContext(ctx, `UPDATE live_activity_devices
		SET last_start_sent=?,start_retry_after=0,apns_env=CASE WHEN ?<>'' THEN ? ELSE apns_env END
		WHERE space_id=? AND device_id=?`, now, resolvedEnv, resolvedEnv, space, recipient)
	return true, err
}
