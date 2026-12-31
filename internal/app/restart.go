package app

import (
	"context"
	"database/sql"
	"log/slog"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
)

// PrepareDesktopRestart suspends all active executions so the desktop can
// restart into a staged update and automatically resume them on startup.
func (a *App) PrepareDesktopRestart(ctx context.Context) error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return conflict("Restart or shutdown already in progress")
	}
	for _, e := range a.active {
		e.mu.Lock()
		err := e.canSuspendLocked()
		e.mu.Unlock()
		if err != nil {
			a.mu.Unlock()
			return err
		}
	}
	a.closed = true
	active := make([]*execution, 0, len(a.active))
	for _, e := range a.active {
		active = append(active, e)
	}
	var suspendErr error
	for _, e := range active {
		if err := e.suspend(ctx); err != nil {
			suspendErr = err
			break
		}
	}
	if suspendErr != nil {
		a.rollbackDesktopRestartLocked(active)
		a.mu.Unlock()
		return suspendErr
	}
	a.mu.Unlock()

	for _, e := range active {
		select {
		case <-e.done:
		case <-ctx.Done():
			a.mu.Lock()
			a.rollbackDesktopRestartLocked(active)
			a.mu.Unlock()
			return ctx.Err()
		}
	}

	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,'1') ON CONFLICT(key) DO UPDATE SET value='1'`, store.DesktopRestartSuspended)
		return err
	}); err != nil {
		a.mu.Lock()
		a.rollbackDesktopRestartLocked(active)
		a.mu.Unlock()
		return err
	}
	return nil
}

// rollbackDesktopRestartLocked restores normal execution admission and resumes
// any runs already persisted as suspended if PrepareDesktopRestart aborts midway.
// Caller holds a.mu.
func (a *App) rollbackDesktopRestartLocked(active []*execution) {
	for _, e := range active {
		e.mu.Lock()
		if !e.finished {
			e.suspendForRestart = false
		}
		e.mu.Unlock()
	}
	if a.ctx.Err() != nil {
		return
	}
	a.closed = false
	a.resumeSuspendedRunsLocked()
	// A retry timer may have fired while admission was closed.
	a.reschedulePendingAutoRetriesLocked()
	a.advanceReadyQueuesLocked()
}

// CancelDesktopRestart reopens admission and resumes runs that were suspended
// for a desktop restart if the desktop relaunch was aborted.
func (a *App) CancelDesktopRestart(ctx context.Context) error {
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE key=?`, store.DesktopRestartSuspended)
		return err
	}); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ctx.Err() != nil {
		return a.ctx.Err()
	}
	a.closed = false
	a.startRestartRecoveryLocked()
	return nil
}

// StartRestartRecovery reserves old runs before the server admits new work.
// Native inspection and continuation run through the usual execution owner.
func (a *App) StartRestartRecovery() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.startRestartRecoveryLocked()
}

func (a *App) startRestartRecoveryLocked() {
	if a.closed {
		return
	}
	for _, entry := range a.restarts {
		run, session, agent, config, err := a.reserveRestart(entry)
		if err != nil {
			slog.Warn("check interrupted execution", "run", entry.ID, "error", err)
			continue
		}
		if run.ID != "" {
			rec := &provider.Recovery{
				NativeTurnID:  run.NativeTurnID,
				Continue:      entry.Continue,
				CrashRecovery: true,
			}
			if config.Type == "claude" && entry.Continue {
				rec.SkipOutputReplay = true
				rec.ItemPrefix = "continue-" + ID() + ":"
			}
			a.launchLocked(run, session, agent.Profile, config, rec)
		}
	}
	a.restarts = nil

	a.resumeSuspendedRunsLocked()
	a.reschedulePendingAutoRetriesLocked()
	a.advanceReadyQueuesLocked()
}

func (a *App) resumeSuspendedRunsLocked() {
	runs, err := store.List[model.Run](a.ctx, a.Store.DB, `SELECT data FROM runs
WHERE coalesce(json_extract(data,'$.resumeAfterShutdown'),0)=1
  AND coalesce(json_extract(data,'$.superseded'),0)=0
  AND status IN ('paused','interrupted')
ORDER BY sequence`)
	if err != nil {
		slog.Warn("list suspended executions", "error", err)
		return
	}
	for _, run := range runs {
		if a.hasActiveSessionLocked(run.SessionID) {
			continue
		}
		switch run.Status {
		case "paused":
			if run.NativeTurnID == nil || *run.NativeTurnID == "" {
				_ = a.clearResumeAfterShutdown(run.ID)
				continue
			}
			if err := a.resumePausedLocked(a.ctx, run.ID, *run.NativeTurnID); err != nil {
				slog.Warn("resume paused execution after restart", "run", run.ID, "error", err)
				_ = a.clearResumeAfterShutdown(run.ID)
			}
		case "interrupted":
			session, sErr := store.Get[model.Session](a.ctx, a.Store.DB, "SELECT data FROM sessions WHERE id=?", run.SessionID)
			if sErr != nil {
				slog.Warn("load session for suspended execution", "run", run.ID, "error", sErr)
				_ = a.clearResumeAfterShutdown(run.ID)
				continue
			}
			if canContinueInterruptedRun(run, session) {
				if _, err := a.continueInterruptedLocked(a.ctx, run.ID, ID(), true); err != nil {
					slog.Warn("continue suspended execution after restart", "run", run.ID, "error", err)
					_ = a.clearResumeAfterShutdown(run.ID)
				}
				continue
			}
			if err := a.restartSuspendedFreshLocked(run.ID); err != nil {
				slog.Warn("restart suspended execution after restart", "run", run.ID, "error", err)
				_ = a.clearResumeAfterShutdown(run.ID)
			}
		}
	}
}

func (a *App) clearResumeAfterShutdown(runID string) error {
	return a.Store.Write(a.ctx, func(tx *sql.Tx) error {
		run, err := store.Get[model.Run](a.ctx, tx, "SELECT data FROM runs WHERE id=?", runID)
		if err != nil {
			return err
		}
		if !run.ResumeAfterShutdown {
			return nil
		}
		run.ResumeAfterShutdown = false
		if err := pauseQueue(tx, run.SessionID); err != nil {
			return err
		}
		return store.SaveRun(tx, run)
	})
}

func (a *App) restartSuspendedFreshLocked(runID string) error {
	var run model.Run
	var session model.Session
	var profile model.Profile
	var config model.Provider
	launched := false
	err := a.Store.Write(a.ctx, func(tx *sql.Tx) error {
		var err error
		run, err = store.Get[model.Run](a.ctx, tx, "SELECT data FROM runs WHERE id=?", runID)
		if err != nil {
			return err
		}
		if run.Superseded || !run.ResumeAfterShutdown || run.Status != "interrupted" || a.hasActiveSessionLocked(run.SessionID) {
			run.ResumeAfterShutdown = false
			return store.SaveRun(tx, run)
		}
		later, err := hasLaterExecutedRun(a.ctx, tx, run.SessionID, run.Sequence)
		if err != nil {
			return err
		}
		session, err = store.Get[model.Session](a.ctx, tx, "SELECT data FROM sessions WHERE id=?", run.SessionID)
		if err != nil {
			return err
		}
		agent, err := store.Get[model.Agent](a.ctx, tx, "SELECT data FROM agents WHERE id=?", run.AgentID)
		if err != nil {
			return err
		}
		if later || agent.Archived {
			run.ResumeAfterShutdown = false
			if err := pauseQueue(tx, run.SessionID); err != nil {
				return err
			}
			return store.SaveRun(tx, run)
		}
		if err := a.checkSessionScope(session); err != nil {
			run.ResumeAfterShutdown = false
			if err := pauseQueue(tx, run.SessionID); err != nil {
				return err
			}
			return store.SaveRun(tx, run)
		}
		config, err = configuredProvider(a.ctx, tx, run.Selection.Provider)
		if err != nil {
			run.ResumeAfterShutdown = false
			if err := pauseQueue(tx, run.SessionID); err != nil {
				return err
			}
			return store.SaveRun(tx, run)
		}
		profile = agent.Profile
		run.Status, run.Error, run.FinishedAt = "starting", "", ""
		run.Items, run.StepCount = []model.Item{}, 0
		run.ModelQueuePosition = nil
		run.NativeTurnID, run.CanPause, run.CanFinishWaiting = nil, false, false
		run.BackgroundTasks, run.BackgroundOutcome = nil, ""
		run.ResumeAfterShutdown = false
		if err := initRunSteerState(tx, &run, session, config); err != nil {
			return err
		}
		if err := store.SaveRun(tx, run); err != nil {
			return err
		}
		if run.AutomationID != "" {
			if _, err := tx.ExecContext(a.ctx, "UPDATE automation_runs SET done=0 WHERE run_id=?", run.ID); err != nil {
				return err
			}
			if err := store.Event(tx, model.Event{Type: "automation-runs"}); err != nil {
				return err
			}
		}
		launched = true
		return nil
	})
	if err == nil && launched {
		a.launchLocked(run, session, profile, config, nil)
	}
	return err
}

func (a *App) advanceReadyQueuesLocked() {
	rows, err := a.Store.DB.QueryContext(a.ctx, `SELECT DISTINCT session_id FROM runs WHERE status='queued' ORDER BY sequence`)
	if err != nil {
		return
	}
	var sessionIDs []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil && id != "" {
			sessionIDs = append(sessionIDs, id)
		}
	}
	rows.Close()
	for _, sessionID := range sessionIDs {
		if a.hasActiveSessionLocked(sessionID) {
			continue
		}
		if err := a.advanceQueueLocked(sessionID); err != nil {
			slog.Warn("advance ready session queue after restart", "session", sessionID, "error", err)
		}
	}
}

func (a *App) reserveRestart(entry store.RestartRun) (run model.Run, session model.Session, agent model.Agent, config model.Provider, err error) {
	err = a.Store.Write(a.ctx, func(tx *sql.Tx) error {
		previous, err := store.Get[model.Run](a.ctx, tx, "SELECT data FROM runs WHERE id=?", entry.ID)
		if err != nil {
			return err
		}
		if previous.Superseded || (previous.Status != "unknown" && !previous.ResumeAfterShutdown) ||
			(previous.NativeTurnID != nil && *previous.NativeTurnID == "") || a.hasActiveSessionLocked(previous.SessionID) {
			return nil
		}
		session, err = store.Get[model.Session](a.ctx, tx, "SELECT data FROM sessions WHERE id=?", previous.SessionID)
		if err != nil || session.NativeID == "" || session.Selection.Provider != previous.Selection.Provider {
			return err
		}
		agent, err = store.Get[model.Agent](a.ctx, tx, "SELECT data FROM agents WHERE id=?", previous.AgentID)
		if err != nil || agent.Archived {
			return err
		}
		config, err = configuredProvider(a.ctx, tx, previous.Selection.Provider)
		if err != nil || (config.Type != "codex" && config.Type != "claude") {
			return err
		}
		if err := store.HydrateRunToolOutputs(a.ctx, tx, &previous); err != nil {
			return err
		}
		run = previous
		run.Status, run.Error, run.FinishedAt = "starting", "", ""
		run.ResumeAfterShutdown = false
		return store.SaveRun(tx, run)
	})
	return run, session, agent, config, err
}
