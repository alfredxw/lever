package app

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"lever/internal/model"
	"lever/internal/store"
)

// A card can be handled before an older unread turn. Only contiguous ranges
// advance the ordinary conversation cursor. Sequence numbers are global, so
// the lower bound is the previous notification in this session, not seq-1.
func addReadRange(ranges []model.ReadRange, r model.ReadRange) []model.ReadRange {
	if r.After >= r.Through {
		return ranges
	}
	i := 0
	for i < len(ranges) && ranges[i].Through < r.After {
		i++
	}
	j := i
	for j < len(ranges) && ranges[j].After <= r.Through {
		r.After = min(r.After, ranges[j].After)
		r.Through = max(r.Through, ranges[j].Through)
		j++
	}
	return slices.Replace(ranges, i, j, r)
}

func keepReadReportsTx(ctx context.Context, tx *sql.Tx) (bool, error) {
	var keep bool
	err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT value->>'$.keepReadReports'
FROM settings WHERE key=? AND json_valid(value)),0)`, taskReminderSettingsKey).Scan(&keep)
	return keep, err
}

// The preference applies at first read. Replaying a cursor or changing the
// preference must not put previously dismissed reports back in the inbox.
func markReadTx(ctx context.Context, tx *sql.Tx, session string, r model.ReadRange, keep bool) error {
	if session == "" || r.Through <= 0 {
		return nil
	}
	c, err := store.Get[model.Conversation](ctx, tx, "SELECT activity FROM sessions WHERE id=? AND activity IS NOT NULL", session)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	r.Through = min(r.Through, c.UnreadSequence)
	r.After = max(r.After, c.ReadSequence)
	if r.Through <= r.After {
		return nil
	}
	start := r.After
	for _, prev := range c.ReadAhead {
		if prev.Through <= start {
			continue
		}
		if prev.After >= r.Through {
			break
		}
		if start == r.After && prev.After <= start && prev.Through >= r.Through {
			return nil
		}
		if keep {
			c.KeptReports = addReadRange(c.KeptReports, model.ReadRange{After: start, Through: prev.After})
		}
		start = max(start, prev.Through)
	}
	if keep {
		c.KeptReports = addReadRange(c.KeptReports, model.ReadRange{After: start, Through: r.Through})
	}
	hadReadAhead := len(c.ReadAhead) > 0
	c.ReadAhead = addReadRange(c.ReadAhead, r)
	if c.ReadAhead[0].After <= c.ReadSequence {
		c.ReadSequence = c.ReadAhead[0].Through
		c.ReadAhead = c.ReadAhead[1:]
	}
	if _, err = tx.ExecContext(ctx, `UPDATE sessions SET activity=json_set(activity,'$.readSequence',?,
'$.readAhead',json(?),'$.keptReports',json(?)) WHERE id=?`, c.ReadSequence, store.JSON(c.ReadAhead), store.JSON(c.KeptReports), session); err != nil {
		return err
	}
	if err = store.Event(tx, model.Event{
		Type: "conversation-read", ChatID: c.ChatID, SessionID: session,
		ReadSequence: c.ReadSequence, ReadAheadChanged: hadReadAhead || len(c.ReadAhead) > 0,
	}); err != nil {
		return err
	}
	return emitSessionLinkedWorkEventsTx(ctx, tx, session, false)
}

func readRequestTx(ctx context.Context, tx *sql.Tx, req model.Request) error {
	if req.PreviousUnreadSequence == nil {
		return nil
	}
	return markReadTx(ctx, tx, req.SessionID, model.ReadRange{After: *req.PreviousUnreadSequence, Through: req.UnreadSequence}, false)
}

// An inline reply acknowledges the displayed result only if the send commits.
// Bind it to the actual destination, including for implicit main sessions.
func readReplyResultTx(ctx context.Context, tx *sql.Tx, session string, receipt model.ResultReceipt) error {
	var prev *int64
	err := tx.QueryRowContext(ctx, `SELECT data->>'$.previousUnreadSequence' FROM runs
WHERE id=? AND session_id=? AND data->>'$.unreadSequence'=? AND status IN ('completed','failed')`,
		receipt.RunID, session, receipt.Sequence).Scan(&prev)
	if errors.Is(err, sql.ErrNoRows) {
		return conflict("Result changed. Refresh before replying.")
	}
	if err != nil {
		return err
	}
	return markResultReadTx(ctx, tx, session, receipt.Sequence, prev, false)
}

// Only use a persisted turn as the receipt source. Never substitute the
// session head, which may already belong to a different turn or request.
func readRunTx(ctx context.Context, tx *sql.Tx, id string) error {
	if id == "" {
		return nil
	}
	var session string
	var seq int64
	var prev *int64
	err := tx.QueryRowContext(ctx, `SELECT session_id,COALESCE(data->>'$.unreadSequence',0),data->>'$.previousUnreadSequence'
FROM runs WHERE id=? AND status NOT IN ('running','waiting_user','starting','queued','cancelling','unknown')`, id).Scan(&session, &seq, &prev)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if seq == 0 {
		return nil
	}
	return markResultReadTx(ctx, tx, session, seq, prev, false)
}

func markResultReadTx(ctx context.Context, tx *sql.Tx, session string, seq int64, prev *int64, keep bool) error {
	if prev == nil {
		// Existing results have their own sequence but lack the predecessor.
		// Bound the lookup to earlier results in this session only.
		prev = new(int64)
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(data->>'$.unreadSequence'),0)
FROM runs WHERE session_id=? AND data->>'$.unreadSequence'<?`, session, seq).Scan(prev); err != nil {
			return err
		}
	}
	return markReadTx(ctx, tx, session, model.ReadRange{After: *prev, Through: seq}, keep)
}

// ReadAutomationReport acknowledges exactly the result that was shown.
// Keeping a report for later changes neither the task nor the read cursor.
func (a *App) ReadAutomationReport(ctx context.Context, id, runID string, sequence int64, keep bool) error {
	if runID == "" || sequence <= 0 {
		return invalid("Missing report identity")
	}
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		var session string
		var prev *int64
		err := tx.QueryRowContext(ctx, `SELECT r.session_id,lr.data->>'$.previousUnreadSequence' `+automationCycleJoin+`
WHERE ar.id=? AND ar.done=0 AND lr.id=? AND lr.data->>'$.unreadSequence'=? AND lr.status='completed'`, id, runID, sequence).Scan(&session, &prev)
		if errors.Is(err, sql.ErrNoRows) {
			return conflict("Report changed. Refresh to view the latest result.")
		}
		if err != nil {
			return err
		}
		if keep {
			if err := keepReportTx(ctx, tx, session, sequence); err != nil {
				return err
			}
			return emitSessionLinkedWorkEventsTx(ctx, tx, session, true)
		}
		retain, err := keepReadReportsTx(ctx, tx)
		if err != nil {
			return err
		}
		return markResultReadTx(ctx, tx, session, sequence, prev, retain)
	})
}

func keepReportTx(ctx context.Context, tx *sql.Tx, session string, sequence int64) error {
	c, err := store.Get[model.Conversation](ctx, tx, "SELECT activity FROM sessions WHERE id=?", session)
	if err != nil {
		return err
	}
	if sequence > c.ReadSequence && !slices.ContainsFunc(c.ReadAhead, func(r model.ReadRange) bool { return r.After < sequence && sequence <= r.Through }) {
		return nil // An unread result already stays in the inbox, including on undo.
	}
	c.KeptReports = addReadRange(c.KeptReports, model.ReadRange{After: sequence - 1, Through: sequence})
	if _, err = tx.ExecContext(ctx, "UPDATE sessions SET activity=json_set(activity,'$.keptReports',json(?)) WHERE id=?", store.JSON(c.KeptReports), session); err != nil {
		return err
	}
	return nil
}

// Only a user action acknowledges the viewed result. A task marking itself
// done during execution must never mark its output read for the user.
func setUserResultDoneTx(ctx context.Context, tx *sql.Tx, id string, done bool, expected int64) error {
	var runID, session string
	var sequence int64
	var wasDone bool
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(notified.id,lr.id,''),COALESCE(r.session_id,''),
 COALESCE(COALESCE(notified.data,lr.data)->>'$.unreadSequence',0),ar.done `+automationAttentionJoin+` WHERE ar.id=?`, id).Scan(&runID, &session, &sequence, &wasDone)
	if err != nil {
		return err
	}
	if expected > 0 && sequence != expected {
		return conflict("Report changed. Refresh to view the latest result.")
	}
	if wasDone != done && sequence > 0 {
		if done {
			// Clients without a result cursor can only acknowledge the original fire.
			if expected == 0 {
				if err := tx.QueryRowContext(ctx, "SELECT COALESCE(run_id,'') FROM automation_runs WHERE id=?", id).Scan(&runID); err != nil {
					return err
				}
			}
			if err := readRunTx(ctx, tx, runID); err != nil {
				return err
			}
		} else {
			// Undo puts the card back without manufacturing another chat unread.
			if err := keepReportTx(ctx, tx, session, sequence); err != nil {
				return err
			}
		}
	}
	return updateAutomationRunDoneTx(ctx, tx, id, "", done)
}
