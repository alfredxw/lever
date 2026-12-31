package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const (
	DefaultTurnChangeDiffBudgetBytes int64 = 256 << 20 // 256 MiB total compressed turn diffs
	DefaultTurnDiffBudgetBytes       int64 = 128 << 20 // 128 MiB total native turn patches in run_turn_diffs
)

// SaveRunChangeDiff persists a compressed materialized unified diff patch for
// one (run, root) pair inside Lever's SQLite store.
func SaveRunChangeDiff(tx *sql.Tx, runID, rootID, encoding string, patch []byte) error {
	if encoding == "" {
		encoding = "gzip"
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := tx.Exec(`INSERT INTO run_change_diffs(run_id,root_id,encoding,patch,size_bytes,created_at)
VALUES(?,?,?,?,?,?)
ON CONFLICT(run_id,root_id) DO UPDATE SET
  encoding=excluded.encoding,
  patch=excluded.patch,
  size_bytes=excluded.size_bytes,
  created_at=excluded.created_at`, runID, rootID, encoding, patch, len(patch), now)
	return err
}

// LoadRunChangeDiff fetches a materialized patch blob for (runID, rootID).
func LoadRunChangeDiff(ctx context.Context, q Queryer, runID, rootID string) ([]byte, string, error) {
	var patch []byte
	var encoding string
	err := q.QueryRowContext(ctx,
		"SELECT patch, encoding FROM run_change_diffs WHERE run_id=? AND root_id=?",
		runID, rootID,
	).Scan(&patch, &encoding)
	return patch, encoding, err
}

// PruneRunChangeDiffs removes the oldest stored turn diff blobs whenever total
// compressed storage exceeds maxBytes. File summaries in runs.data remain intact.
func (s *Store) PruneRunChangeDiffs(ctx context.Context, maxBytes int64) (int, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultTurnChangeDiffBudgetBytes
	}
	var total int64
	if err := s.ReadDB().QueryRowContext(ctx, "SELECT COALESCE(SUM(size_bytes),0) FROM run_change_diffs").Scan(&total); err != nil {
		return 0, err
	}
	if total <= maxBytes {
		return 0, nil
	}
	type candidate struct {
		runID  string
		rootID string
		size   int64
	}
	rows, err := s.ReadDB().QueryContext(ctx, "SELECT run_id, root_id, size_bytes FROM run_change_diffs ORDER BY created_at ASC, rowid ASC")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var victims []candidate
	excess := total - maxBytes
	for excess > 0 && rows.Next() {
		var c candidate
		if err := rows.Scan(&c.runID, &c.rootID, &c.size); err != nil {
			return 0, err
		}
		victims = append(victims, c)
		excess -= c.size
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	if len(victims) == 0 {
		return 0, nil
	}
	err = s.Write(ctx, func(tx *sql.Tx) error {
		for _, v := range victims {
			if _, err := tx.ExecContext(ctx, "DELETE FROM run_change_diffs WHERE run_id=? AND root_id=?", v.runID, v.rootID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(victims), nil
}

// PruneRunTurnDiffs removes the oldest stored native turn patches from
// run_turn_diffs whenever total stored bytes exceed maxBytes. File summaries
// in runs.data remain intact.
func (s *Store) PruneRunTurnDiffs(ctx context.Context, maxBytes int64) (int, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultTurnDiffBudgetBytes
	}
	var total int64
	if err := s.ReadDB().QueryRowContext(ctx, "SELECT COALESCE(SUM(LENGTH(CAST(patch AS BLOB))),0) FROM run_turn_diffs").Scan(&total); err != nil {
		return 0, err
	}
	if total <= maxBytes {
		return 0, nil
	}
	type candidate struct {
		runID string
		size  int64
	}
	rows, err := s.ReadDB().QueryContext(ctx, `SELECT d.run_id, LENGTH(CAST(d.patch AS BLOB))
FROM run_turn_diffs d
LEFT JOIN runs r ON r.id = d.run_id
ORDER BY COALESCE(r.sequence, 0) ASC, d.rowid ASC`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var victims []candidate
	excess := total - maxBytes
	for excess > 0 && rows.Next() {
		var c candidate
		if err := rows.Scan(&c.runID, &c.size); err != nil {
			return 0, err
		}
		victims = append(victims, c)
		excess -= c.size
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	if len(victims) == 0 {
		return 0, nil
	}
	err = s.Write(ctx, func(tx *sql.Tx) error {
		for _, v := range victims {
			if _, err := tx.ExecContext(ctx, "DELETE FROM run_turn_diffs WHERE run_id=?", v.runID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(victims), nil
}
