package channelcore

import (
	"context"
	"database/sql"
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
