package store

import (
	"context"
	"database/sql"
	"time"
)

const DefaultTurnChangeDiffBudgetBytes int64 = 256 << 20 // 256 MiB total compressed turn diffs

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
	for rows.Next() && excess > 0 {
		var c candidate
		if err := rows.Scan(&c.runID, &c.rootID, &c.size); err != nil {
			return 0, err
		}
		victims = append(victims, c)
		excess -= c.size
	}
	if err := rows.Err(); err != nil {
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
