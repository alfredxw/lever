package app

import (
	"context"
	"database/sql"
	"strings"

	"lever/internal/model"
	"lever/internal/store"
)

// resurfaceSnoozedForRunTx clears active snooze timers on any linked issue or
// automation run when a run enters a blocking state (pending user request,
// actionable alert/error, or unexpected failure) so items do not stay hidden
// inside the Snoozed view while waiting on user action.
func resurfaceSnoozedForRunTx(ctx context.Context, tx *sql.Tx, run model.Run) error {
	runID := strings.TrimSpace(run.ID)
	sessionID := strings.TrimSpace(run.SessionID)
	taskID := ""
	if run.Task != nil {
		taskID = strings.TrimSpace(run.Task.ID)
	}
	if runID == "" && sessionID == "" && taskID == "" {
		return nil
	}

	var issuesCleared, automationsCleared bool

	if res, err := tx.ExecContext(ctx, `
UPDATE automation_runs
SET snoozed_until = 0
WHERE snoozed_until > 0
  AND done = 0
  AND (
    (?1 <> '' AND run_id = ?1)
    OR (?2 <> '' AND run_id IN (SELECT id FROM runs WHERE session_id = ?2))
    OR (?3 <> '' AND id = ?3)
  )`, runID, sessionID, taskID); err != nil {
		return err
	} else if n, _ := res.RowsAffected(); n > 0 {
		automationsCleared = true
	}

	if res, err := tx.ExecContext(ctx, `
UPDATE issues
SET snoozed_until = 0, updated_at = ?4
WHERE snoozed_until > 0
  AND deleted = 0
  AND archived = 0
  AND status NOT IN ('done', 'cancelled')
  AND (
    (?2 <> '' AND session_id = ?2)
    OR (?3 <> '' AND id = ?3)
    OR (?1 <> '' AND source_kind = 'automation' AND id IN (SELECT id FROM automation_runs WHERE run_id = ?1))
    OR (?2 <> '' AND source_kind = 'automation' AND id IN (SELECT ar.id FROM automation_runs ar JOIN runs r ON r.id = ar.run_id WHERE r.session_id = ?2))
  )`, runID, sessionID, taskID, now()); err != nil {
		return err
	} else if n, _ := res.RowsAffected(); n > 0 {
		issuesCleared = true
	}

	if issuesCleared {
		if err := store.Event(tx, model.Event{Type: "issues"}); err != nil {
			return err
		}
	}
	if automationsCleared {
		if err := store.Event(tx, model.Event{Type: "automations"}); err != nil {
			return err
		}
	}
	return nil
}
