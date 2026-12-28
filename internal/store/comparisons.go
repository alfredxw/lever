package store

import (
	"context"
	"database/sql"

	"lever/internal/model"
)

func (s *Store) ComparisonResultsLazy(ctx context.Context, id string, lazyToolOutputs bool) ([]model.ComparisonResult, error) {
	tx, err := s.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	comparison, err := Get[model.Comparison](ctx, tx, "SELECT data FROM comparisons WHERE id=?", id)
	if err != nil {
		return nil, err
	}
	results := make([]model.ComparisonResult, 0, len(comparison.SessionIDs))
	for _, sessionID := range comparison.SessionIDs {
		session, err := Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", sessionID)
		if err != nil {
			return nil, err
		}
		run, err := Get[model.Run](ctx, tx, `SELECT data FROM runs WHERE session_id=?
AND json_extract(data,'$.comparisonId')=? ORDER BY sequence DESC LIMIT 1`, sessionID, id)
		if err != nil {
			return nil, err
		}
		if !lazyToolOutputs {
			if err := HydrateRunToolOutputs(ctx, tx, &run); err != nil {
				return nil, err
			}
		}
		requests, err := List[model.Request](ctx, tx, "SELECT data FROM requests WHERE run_id=? ORDER BY rowid", run.ID)
		if err != nil {
			return nil, err
		}
		results = append(results, model.ComparisonResult{Session: session, Run: run, Requests: requests})
	}
	return results, tx.Commit()
}
