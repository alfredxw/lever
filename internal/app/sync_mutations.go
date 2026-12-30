package app

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

const maxSyncMutationsPerBatch = 200

// ApplySyncMutations executes an ordered batch of client-originated state
// mutations (read/unread/clear/restore/pin) in a single atomic SQLite
// transaction with per-controller monotonic ID idempotency. Already-processed
// IDs (id <= lastMutationId) return their cached receipt without re-applying,
// guaranteeing that delayed retries or offline dropbox envelopes never overwrite
// newer state.
func (a *App) ApplySyncMutations(
	ctx context.Context,
	scope model.SharedScope,
	controllerID string,
	mutations []model.SyncMutation,
	canAccess func(ctx context.Context, tx *sql.Tx, sessionID string) (bool, error),
) (model.SyncMutationsResponse, error) {
	controllerID = strings.TrimSpace(controllerID)
	if controllerID == "" {
		controllerID = "local"
	}
	if len(mutations) > maxSyncMutationsPerBatch {
		return model.SyncMutationsResponse{}, invalid("Too many sync mutations in one batch")
	}
	ordered := slices.Clone(mutations)
	slices.SortStableFunc(ordered, func(x, y model.SyncMutation) int {
		switch {
		case x.ID < y.ID:
			return -1
		case x.ID > y.ID:
			return 1
		default:
			return 0
		}
	})
	for _, m := range ordered {
		if m.ID <= 0 {
			return model.SyncMutationsResponse{}, invalid("Each sync mutation must carry a positive monotonic id")
		}
	}

	var resp model.SyncMutationsResponse
	resp.Results = make([]model.SyncMutationResult, 0, len(ordered))
	var finishedPaused []model.Run

	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		lastID, err := store.ClientLastMutationIDTx(ctx, tx, scope.HubID, scope.SpaceID, controllerID)
		if err != nil {
			return err
		}
		keepReports, err := keepReadReportsTx(ctx, tx)
		if err != nil {
			return err
		}
		batchTime := time.Now().UnixMilli()
		advanced := false

		for _, m := range ordered {
			if m.ID <= lastID {
				if cached, ok, cerr := store.LoadSyncMutationResultTx(ctx, tx, scope.HubID, scope.SpaceID, controllerID, m.ID); cerr != nil {
					return cerr
				} else if ok {
					resp.Results = append(resp.Results, cached)
				} else {
					resp.Results = append(resp.Results, model.SyncMutationResult{
						ID:        m.ID,
						Status:    "ignored",
						Reason:    "duplicate",
						SessionID: m.SessionID,
					})
				}
				continue
			}

			res := model.SyncMutationResult{
				ID:        m.ID,
				Status:    "applied",
				SessionID: m.SessionID,
			}

			sessionID := strings.TrimSpace(m.SessionID)
			if sessionID == "" {
				res.Status = "rejected"
				res.Reason = "invalid_session"
			} else if canAccess != nil {
				allowed, aerr := canAccess(ctx, tx, sessionID)
				if aerr != nil {
					return aerr
				}
				if !allowed {
					res.Status = "rejected"
					res.Reason = "not_found"
				}
			}

			if res.Status == "applied" {
				switch m.Kind {
				case "read":
					if m.Sequence <= 0 {
						res.Status = "rejected"
						res.Reason = "invalid_sequence"
					} else {
						if err := markReadWithOptionsTx(ctx, tx, sessionID, model.ReadRange{Through: m.Sequence}, keepReports, readMarkOptions{readAt: batchTime}); err != nil {
							return err
						}
						if err := acknowledgeParentReceiptsForReadSessionTx(ctx, tx, sessionID, m.Sequence, batchTime); err != nil {
							return err
						}
					}
				case "unread":
					if err := markManualUnreadTx(ctx, tx, sessionID); err != nil {
						return err
					}
				case "clear":
					if m.Sequence <= 0 {
						res.Status = "rejected"
						res.Reason = "invalid_sequence"
						break
					}
					applied, reason, cerr := clearSessionTx(ctx, tx, model.ClearMark{
						SessionID: sessionID,
						Sequence:  m.Sequence,
						MarkRead:  m.MarkRead,
					}, keepReports, batchTime, &finishedPaused)
					if cerr != nil {
						return cerr
					}
					if !applied {
						res.Status = "rejected"
						res.Reason = reason
					}
				case "restore":
					applied, reason, cerr := clearSessionTx(ctx, tx, model.ClearMark{
						SessionID: sessionID,
						Sequence:  0,
					}, keepReports, batchTime, &finishedPaused)
					if cerr != nil {
						return cerr
					}
					if !applied {
						res.Status = "rejected"
						res.Reason = reason
					}
				case "pin":
					if err := pinSessionTx(ctx, tx, model.PinMark{
						SessionID: sessionID,
						PinnedAt:  m.PinnedAt,
					}); err != nil {
						return err
					}
				default:
					res.Status = "rejected"
					res.Reason = "unsupported_kind"
				}
			}

			lastID = m.ID
			advanced = true
			if err := store.RecordSyncMutationResultTx(ctx, tx, scope.HubID, scope.SpaceID, controllerID, res); err != nil {
				return err
			}
			resp.Results = append(resp.Results, res)
		}

		if advanced {
			if err := store.AdvanceClientLastMutationIDTx(ctx, tx, scope.HubID, scope.SpaceID, controllerID, lastID); err != nil {
				return err
			}
		}
		resp.LastMutationID = lastID
		cursor, err := a.Store.CurrentCursorTx(ctx, tx)
		if err != nil {
			return err
		}
		resp.SyncCursor = &cursor
		return nil
	})
	if err != nil {
		return model.SyncMutationsResponse{}, err
	}
	if len(finishedPaused) > 0 {
		a.mu.Lock()
		for _, pr := range finishedPaused {
			a.onRunTerminatedLocked(pr, runTerminationOptions{})
		}
		a.mu.Unlock()
	}
	return resp, nil
}
