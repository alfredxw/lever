package channelcore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"lever/internal/store"
)

// DefaultInboundDedupTTL covers at-least-once platform redelivery windows
// (for example 15s / 5m / 1h / 6h) with margin across daemon restarts.
const DefaultInboundDedupTTL = 8 * time.Hour

// ClaimInbound atomically reserves (channel, bindingID, msgID) in SQLite.
// Returns true on first claim; false when an unexpired record already exists.
// Empty msgID cannot be deduplicated and returns true so messages are never dropped.
func ClaimInbound(ctx context.Context, st *store.Store, channel, bindingID, msgID string, ttl time.Duration) (bool, error) {
	if st == nil || channel == "" || bindingID == "" || msgID == "" {
		return true, nil
	}
	if ttl <= 0 {
		ttl = DefaultInboundDedupTTL
	}
	nowMs := time.Now().UnixMilli()
	expMs := nowMs + ttl.Milliseconds()
	claimed := false
	err := st.Write(ctx, func(tx *sql.Tx) error {
		// Remove expired record for this key if present before attempting claim.
		if _, err := tx.ExecContext(ctx,
			"DELETE FROM channel_inbound_dedup WHERE channel=? AND binding_id=? AND remote_msg_id=? AND expires_at<=?",
			channel, bindingID, msgID, nowMs); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx,
			"INSERT OR IGNORE INTO channel_inbound_dedup(channel,binding_id,remote_msg_id,expires_at) VALUES(?,?,?,?)",
			channel, bindingID, msgID, expMs)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		claimed = n > 0
		return nil
	})
	return claimed, err
}

// ReleaseInbound deletes an inbound claim on a transient failure where no
// user-visible side effect occurred so platform retries can re-process it.
func ReleaseInbound(ctx context.Context, st *store.Store, channel, bindingID, msgID string) error {
	if st == nil || channel == "" || bindingID == "" || msgID == "" {
		return nil
	}
	return st.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			"DELETE FROM channel_inbound_dedup WHERE channel=? AND binding_id=? AND remote_msg_id=?",
			channel, bindingID, msgID)
		return err
	})
}

// PruneExpiredInbound removes expired deduplication entries.
func PruneExpiredInbound(ctx context.Context, st *store.Store) error {
	if st == nil {
		return nil
	}
	nowMs := time.Now().UnixMilli()
	return st.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM channel_inbound_dedup WHERE expires_at<=?", nowMs)
		return err
	})
}

// GetCursor returns the persisted catch-up position for (bindingID, remoteChatID).
func GetCursor(ctx context.Context, q store.Queryer, bindingID, remoteChatID string) (int64, bool, error) {
	if q == nil || bindingID == "" || remoteChatID == "" {
		return 0, false, nil
	}
	var pos int64
	err := q.QueryRowContext(ctx,
		"SELECT last_position FROM channel_cursors WHERE binding_id=? AND remote_chat_id=?",
		bindingID, remoteChatID).Scan(&pos)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return pos, true, nil
}

// AdvanceCursor monotonically advances the persisted catch-up position.
func AdvanceCursor(ctx context.Context, st *store.Store, bindingID, remoteChatID string, pos int64) error {
	if st == nil || bindingID == "" || remoteChatID == "" || pos < 0 {
		return nil
	}
	nowMs := time.Now().UnixMilli()
	return st.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
INSERT INTO channel_cursors(binding_id,remote_chat_id,last_position,updated_at) VALUES(?,?,?,?)
ON CONFLICT(binding_id,remote_chat_id) DO UPDATE SET
  last_position=CASE WHEN excluded.last_position>channel_cursors.last_position THEN excluded.last_position ELSE channel_cursors.last_position END,
  updated_at=excluded.updated_at`,
			bindingID, remoteChatID, pos, nowMs)
		return err
	})
}
