package app

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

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

type readMarkOptions struct {
	readAt               int64
	preserveManualUnread bool
}

// The preference applies at first read. Replaying a cursor or changing the
// preference must not put previously dismissed reports back in the inbox.
func markReadTx(ctx context.Context, tx *sql.Tx, session string, r model.ReadRange, keep bool) error {
	return markReadWithOptionsTx(ctx, tx, session, r, keep, readMarkOptions{})
}

func markReadWithOptionsTx(ctx context.Context, tx *sql.Tx, session string, r model.ReadRange, keep bool, opts readMarkOptions) error {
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
	clearManual := !opts.preserveManualUnread && r.After == 0 && c.ManualUnreadSequence > 0
	r.Through = min(r.Through, c.UnreadSequence)
	r.After = max(r.After, c.ReadSequence)
	readAt := opts.readAt
	if readAt <= 0 {
		readAt = time.Now().UnixMilli()
	}
	readAt = max(readAt, c.ReadAt)
	if r.Through <= r.After {
		if !clearManual {
			return nil
		}
		if _, err = tx.ExecContext(ctx, `UPDATE sessions SET activity=json_set(json_remove(activity,'$.manualUnreadSequence'),'$.readAt',?) WHERE id=?`, readAt, session); err != nil {
			return err
		}
		if err = store.Event(tx, model.Event{
			Type: "conversation-read", ChatID: c.ChatID, SessionID: session,
			ReadSequence: c.ReadSequence, ReadAt: readAt,
		}); err != nil {
			return err
		}
		return emitSessionLinkedWorkEventsTx(ctx, tx, session, false)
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
			if !clearManual {
				return nil
			}
			if _, err = tx.ExecContext(ctx, `UPDATE sessions SET activity=json_set(json_remove(activity,'$.manualUnreadSequence'),'$.readAt',?) WHERE id=?`, readAt, session); err != nil {
				return err
			}
			if err = store.Event(tx, model.Event{
				Type: "conversation-read", ChatID: c.ChatID, SessionID: session,
				ReadSequence: c.ReadSequence, ReadAt: readAt,
			}); err != nil {
				return err
			}
			return emitSessionLinkedWorkEventsTx(ctx, tx, session, false)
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
	dropManual := !opts.preserveManualUnread && (clearManual || (c.ManualUnreadSequence > 0 && c.ReadSequence >= c.ManualUnreadSequence))
	updateSQL := `UPDATE sessions SET activity=json_set(activity,'$.readSequence',?,
'$.readAt',?,'$.readAhead',json(?),'$.keptReports',json(?)) WHERE id=?`
	if dropManual {
		updateSQL = `UPDATE sessions SET activity=json_set(json_remove(activity,'$.manualUnreadSequence'),'$.readSequence',?,
'$.readAt',?,'$.readAhead',json(?),'$.keptReports',json(?)) WHERE id=?`
		c.ManualUnreadSequence = 0
	}
	if _, err = tx.ExecContext(ctx, updateSQL, c.ReadSequence, readAt, store.JSON(c.ReadAhead), store.JSON(c.KeptReports), session); err != nil {
		return err
	}
	if err = store.Event(tx, model.Event{
		Type: "conversation-read", ChatID: c.ChatID, SessionID: session,
		ReadSequence: c.ReadSequence, ReadAt: readAt,
		ManualUnreadSequence: c.ManualUnreadSequence,
		ReadAheadChanged:     hadReadAhead || len(c.ReadAhead) > 0,
	}); err != nil {
		return err
	}
	return emitSessionLinkedWorkEventsTx(ctx, tx, session, false)
}

// markManualUnreadTx marks a conversation unread in the sidebar without
// rolling back readSequence/readAhead/keptReports, so older clients and
// already-dismissed attention reports are never corrupted.
func markManualUnreadTx(ctx context.Context, tx *sql.Tx, session string) error {
	if session == "" {
		return nil
	}
	c, err := store.Get[model.Conversation](ctx, tx, "SELECT activity FROM sessions WHERE id=? AND activity IS NOT NULL", session)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	manualSeq := max(c.UnreadSequence, int64(1))
	wasCleared := c.ClearedSequence > 0
	if c.ManualUnreadSequence == manualSeq && !wasCleared {
		return nil
	}
	if _, err = tx.ExecContext(ctx, `UPDATE sessions
SET activity=json_set(json_remove(activity,'$.clearedSequence','$.clearedAt'),'$.manualUnreadSequence',?)
WHERE id=? AND activity IS NOT NULL`, manualSeq, session); err != nil {
		return err
	}
	if err = store.Event(tx, model.Event{
		Type:                 "conversation-read",
		ChatID:               c.ChatID,
		SessionID:            session,
		ReadSequence:         c.ReadSequence,
		ReadAt:               c.ReadAt,
		ManualUnreadSequence: manualSeq,
	}); err != nil {
		return err
	}
	if wasCleared {
		if err = store.Event(tx, model.Event{
			Type:      "conversation-cleared",
			ChatID:    c.ChatID,
			SessionID: session,
		}); err != nil {
			return err
		}
	}
	return nil
}

// sessionHasProtectedAttentionTx reports whether a session owns an unresolved
// decision notification or failed automation run that must never be silently
// cleared from the sidebar.
func sessionHasProtectedAttentionTx(ctx context.Context, tx *sql.Tx, sessionID string) (bool, error) {
	if sessionID == "" {
		return false, nil
	}
	var protected bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(
  SELECT 1 `+automationAttentionJoin+`
  WHERE ar.done=0
    AND r.session_id=?1
    AND (
      notified.id IS NOT NULL
      OR COALESCE(lr.status, r.status, ar.status) IN ('waiting_user','failed')
      OR (
        CASE
          WHEN lr.id IS NOT NULL AND lr.id <> r.id THEN COALESCE(lr.data->>'$.error', '')
          ELSE COALESCE(NULLIF(ar.error, ''), r.data->>'$.error', '')
        END
      ) <> ''
    )
)`, sessionID).Scan(&protected)
	return protected, err
}

// ProtectedAttentionSessionsTx returns the set of session IDs that currently
// own an unresolved decision notification or failed automation run and therefore
// cannot be cleared from the sidebar.
func ProtectedAttentionSessionsTx(ctx context.Context, q store.Queryer) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT DISTINCT r.session_id `+automationAttentionJoin+`
  WHERE ar.done=0
    AND r.session_id<>''
    AND (
      notified.id IS NOT NULL
      OR COALESCE(lr.status, r.status, ar.status) IN ('waiting_user','failed')
      OR (
        CASE
          WHEN lr.id IS NOT NULL AND lr.id <> r.id THEN COALESCE(lr.data->>'$.error', '')
          ELSE COALESCE(NULLIF(ar.error, ''), r.data->>'$.error', '')
        END
      ) <> ''
    )`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if id != "" {
			out[id] = true
		}
	}
	return out, rows.Err()
}

// ApplyProtectedAttention stamps ProtectedAttention onto projected conversations.
func ApplyProtectedAttention(conversations []model.Conversation, protected map[string]bool) {
	if len(protected) == 0 {
		return
	}
	for i := range conversations {
		if protected[conversations[i].ID] {
			conversations[i].ProtectedAttention = true
		}
	}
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

func parseTimestampMs(raw string) int64 {
	if raw == "" {
		return 0
	}
	if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return parsed.UnixMilli()
	}
	return 0
}

// acknowledgeDelegatedChildRunTx clears the unread range of a specific child
// run once its parent turn has completed reporting the receipt back upstream.
// Explicit manual unread markers and unrelated turns on the same session stay
// intact, and unconfirmed ("unknown") child runs remain unread for inspection.
func acknowledgeDelegatedChildRunTx(ctx context.Context, tx *sql.Tx, childRunID string, readAt int64) error {
	return acknowledgeRunRangeTx(ctx, tx, childRunID, readAt)
}

func acknowledgeRunRangeTx(ctx context.Context, tx *sql.Tx, runID string, readAt int64) error {
	if runID == "" {
		return nil
	}
	var session string
	var seq int64
	var prev *int64
	err := tx.QueryRowContext(ctx, `SELECT session_id,COALESCE(data->>'$.unreadSequence',0),data->>'$.previousUnreadSequence'
FROM runs WHERE id=? AND status NOT IN ('running','waiting_user','starting','queued','cancelling','unknown')`, runID).Scan(&session, &seq, &prev)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if seq == 0 {
		return nil
	}
	opts := readMarkOptions{readAt: readAt, preserveManualUnread: true}
	// Acknowledge any non-pending (e.g. expired) requests owned by this run
	// so its unread interval is contiguous without crossing into prior runs.
	reqs, err := store.List[model.Request](ctx, tx, `SELECT data FROM requests WHERE run_id=? AND status<>'pending'`, runID)
	if err != nil {
		return err
	}
	for _, req := range reqs {
		if req.PreviousUnreadSequence != nil && req.UnreadSequence > 0 {
			if err := markReadWithOptionsTx(ctx, tx, req.SessionID, model.ReadRange{After: *req.PreviousUnreadSequence, Through: req.UnreadSequence}, false, opts); err != nil {
				return err
			}
		}
	}
	if prev == nil {
		prev = new(int64)
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(data->>'$.unreadSequence'),0)
FROM runs WHERE session_id=? AND data->>'$.unreadSequence'<?`, session, seq).Scan(prev); err != nil {
			return err
		}
	}
	return markReadWithOptionsTx(ctx, tx, session, model.ReadRange{After: *prev, Through: seq}, false, opts)
}

// maybeAcknowledgeWakeRunFromChildReadsTx marks a pure receipt-summary wake run
// as read once every local child run it summarized has been directly read by
// the user (and no remote receipts remain unverified). Synchronous user turns
// that merely called delegate_wait have no DelegationReceipts and are untouched.
func maybeAcknowledgeWakeRunFromChildReadsTx(ctx context.Context, tx *sql.Tx, wakeRunID string, readAt int64) error {
	if wakeRunID == "" {
		return nil
	}
	var isCompletedReceiptWake bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
  SELECT 1 FROM runs
  WHERE id=? AND status='completed'
    AND json_array_length(COALESCE(json_extract(data,'$.delegationReceipts'),'[]')) > 0
)`, wakeRunID).Scan(&isCompletedReceiptWake); err != nil || !isCompletedReceiptWake {
		return err
	}
	var localTotal, localUnread, remoteTotal int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN child_read_by_user=0 THEN 1 ELSE 0 END), 0)
FROM delegation_runs WHERE wake_run_id=?`, wakeRunID).Scan(&localTotal, &localUnread); err != nil {
		return err
	}
	if localTotal == 0 || localUnread > 0 {
		return nil
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM remote_delegation_runs WHERE wake_run_id=?`, wakeRunID).Scan(&remoteTotal); err != nil {
		return err
	}
	if remoteTotal > 0 {
		return nil
	}
	return acknowledgeRunRangeTx(ctx, tx, wakeRunID, readAt)
}

// acknowledgeParentReceiptsForReadSessionTx records explicit user reads on any
// completed delegated child runs in sessionID through throughSeq, and clears
// the corresponding main-chat receipt wake run(s) once all of their summarized
// child runs have been read by the user.
func acknowledgeParentReceiptsForReadSessionTx(ctx context.Context, tx *sql.Tx, sessionID string, throughSeq int64, readAt int64) error {
	if sessionID == "" || throughSeq <= 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT dr.id, dr.wake_run_id
FROM delegation_runs dr
JOIN runs c ON c.id=dr.child_run_id
WHERE c.session_id=?
  AND c.status NOT IN ('running','waiting_user','starting','queued','cancelling','unknown')
  AND COALESCE(CAST(c.data->>'$.unreadSequence' AS INTEGER), 0) <= ?
  AND dr.child_read_by_user=0`, sessionID, throughSeq)
	if err != nil {
		return err
	}
	var drIDs []string
	var wakeIDs []string
	seenWake := map[string]bool{}
	for rows.Next() {
		var drID, wakeID string
		if err := rows.Scan(&drID, &wakeID); err != nil {
			rows.Close()
			return err
		}
		drIDs = append(drIDs, drID)
		if wakeID != "" && !seenWake[wakeID] {
			seenWake[wakeID] = true
			wakeIDs = append(wakeIDs, wakeID)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(drIDs) == 0 {
		return nil
	}
	for _, drID := range drIDs {
		if _, err := tx.ExecContext(ctx, `UPDATE delegation_runs SET child_read_by_user=1 WHERE id=?`, drID); err != nil {
			return err
		}
	}
	for _, wakeID := range wakeIDs {
		if err := maybeAcknowledgeWakeRunFromChildReadsTx(ctx, tx, wakeID, readAt); err != nil {
			return err
		}
	}
	return nil
}

// acknowledgeActedNotificationsTx marks a completed custom-notified run read
// when the user has already acted on or acknowledged every notification emitted
// by that run before completion (and no pending requests remain). This prevents
// a run that was acknowledged mid-flight from reappearing unread on finish.
func acknowledgeActedNotificationsTx(ctx context.Context, tx *sql.Tx, run model.Run) error {
	if run.Status != "completed" || run.ID == "" || !run.CustomNotified {
		return nil
	}
	// Re-read the persisted run snapshot inside this transaction so any
	// concurrent mid-run notification receipt merged by SaveRunSnapshot is visible.
	persisted, err := store.Get[model.Run](ctx, tx, `SELECT data FROM runs WHERE id=? AND status='completed'`, run.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !persisted.CustomNotified || !allNotificationsActed(persisted.Notifications) || persisted.UnreadSequence <= 0 {
		return nil
	}
	var hasPendingReq bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM requests WHERE run_id=? AND status='pending')`, run.ID).Scan(&hasPendingReq); err != nil {
		return err
	}
	if hasPendingReq {
		return nil
	}
	prev := persisted.PreviousUnreadSequence
	if prev == nil {
		prev = new(int64)
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(data->>'$.unreadSequence'),0)
FROM runs WHERE session_id=? AND data->>'$.unreadSequence'<?`, persisted.SessionID, persisted.UnreadSequence).Scan(prev); err != nil {
			return err
		}
	}
	readAt := parseTimestampMs(persisted.FinishedAt)
	if readAt <= 0 {
		readAt = time.Now().UnixMilli()
	}
	return markReadWithOptionsTx(ctx, tx, persisted.SessionID, model.ReadRange{After: *prev, Through: persisted.UnreadSequence}, false, readMarkOptions{
		readAt:               readAt,
		preserveManualUnread: true,
	})
}

// acknowledgeDelegationReceiptsTx runs inside the parent run's terminal commit
// transaction when a receipt turn (or synchronous delegate_wait turn) finishes
// cleanly. Local child runs have their receipted unread ranges acknowledged and
// a delegations event refreshes remote receipt completion timestamps.
func acknowledgeDelegationReceiptsTx(ctx context.Context, tx *sql.Tx, wakeRun model.Run) error {
	if wakeRun.Status != "completed" || wakeRun.ID == "" {
		return nil
	}
	readAt := parseTimestampMs(wakeRun.FinishedAt)
	if readAt <= 0 {
		readAt = time.Now().UnixMilli()
	}
	seen := make(map[string]bool, len(wakeRun.DelegationReceipts))
	localChildRunIDs := make([]string, 0, len(wakeRun.DelegationReceipts))
	hasDelegation := false
	for _, rec := range wakeRun.DelegationReceipts {
		hasDelegation = true
		if rec.DeviceID == "" && rec.RunID != "" && !seen[rec.RunID] {
			seen[rec.RunID] = true
			localChildRunIDs = append(localChildRunIDs, rec.RunID)
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT child_run_id FROM delegation_runs WHERE wake_run_id=? ORDER BY created_at`, wakeRun.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var childRunID string
		if err := rows.Scan(&childRunID); err != nil {
			rows.Close()
			return err
		}
		hasDelegation = true
		if childRunID != "" && !seen[childRunID] {
			seen[childRunID] = true
			localChildRunIDs = append(localChildRunIDs, childRunID)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !hasDelegation {
		var hasRemote bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM remote_delegation_runs WHERE wake_run_id=?)`, wakeRun.ID).Scan(&hasRemote); err != nil {
			return err
		}
		hasDelegation = hasRemote
	}
	if !hasDelegation {
		return nil
	}
	for _, childRunID := range localChildRunIDs {
		if err := acknowledgeDelegatedChildRunTx(ctx, tx, childRunID, readAt); err != nil {
			return err
		}
	}
	if err := maybeAcknowledgeWakeRunFromChildReadsTx(ctx, tx, wakeRun.ID, readAt); err != nil {
		return err
	}
	if wakeRun.ChatID != "" {
		if err := store.Event(tx, model.Event{Type: "delegations", ChatID: wakeRun.ChatID}); err != nil {
			return err
		}
	}
	return nil
}

// reconcileCompletedDelegationReceipts backfills read cursors for child runs
// whose parent receipt turn already completed before this rule existed.
func (a *App) reconcileCompletedDelegationReceipts(ctx context.Context) error {
	type pendingAck struct {
		childRunID string
		finishedAt string
	}
	rows, err := a.Store.ReadDB().QueryContext(ctx, `SELECT dr.child_run_id,
  COALESCE(NULLIF(json_extract(wake.data,'$.finishedAt'),''), COALESCE(json_extract(wake.data,'$.createdAt'),''))
FROM delegation_runs dr
JOIN runs wake ON wake.id=dr.wake_run_id
JOIN runs child ON child.id=dr.child_run_id
JOIN sessions s ON s.id=child.session_id
WHERE dr.wake_run_id<>''
  AND wake.status='completed'
  AND child.status NOT IN ('running','waiting_user','starting','queued','cancelling','unknown')
  AND s.activity IS NOT NULL
  AND COALESCE(json_extract(child.data,'$.unreadSequence'),0) > 0
  AND COALESCE(json_extract(child.data,'$.unreadSequence'),0) > COALESCE(json_extract(s.activity,'$.readSequence'),0)
  AND NOT EXISTS (
    SELECT 1 FROM json_each(CASE WHEN json_type(s.activity,'$.readAhead')='array' THEN json_extract(s.activity,'$.readAhead') ELSE '[]' END) ra
    WHERE CAST(json_extract(ra.value,'$.after') AS INTEGER) < CAST(json_extract(child.data,'$.unreadSequence') AS INTEGER)
      AND CAST(json_extract(ra.value,'$.through') AS INTEGER) >= CAST(json_extract(child.data,'$.unreadSequence') AS INTEGER)
  )
ORDER BY COALESCE(json_extract(child.data,'$.unreadSequence'),0)`)
	if err != nil {
		return err
	}
	var pending []pendingAck
	for rows.Next() {
		var item pendingAck
		if err := rows.Scan(&item.childRunID, &item.finishedAt); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, item)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(pending) == 0 {
		return nil
	}
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, item := range pending {
			if err := acknowledgeDelegatedChildRunTx(ctx, tx, item.childRunID, parseTimestampMs(item.finishedAt)); err != nil {
				return err
			}
		}
		return nil
	})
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
