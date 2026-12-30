package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"lever/internal/model"
)

const syncStateDDL = `CREATE TABLE IF NOT EXISTS sync_changes(
  kind TEXT NOT NULL,
  entity_id TEXT NOT NULL,
  chat_id TEXT NOT NULL DEFAULT '',
  seq INTEGER NOT NULL,
  PRIMARY KEY(kind, entity_id)
);
CREATE INDEX IF NOT EXISTS sync_changes_seq ON sync_changes(seq);
CREATE TABLE IF NOT EXISTS sync_clients(
  scope_hub TEXT NOT NULL,
  scope_space TEXT NOT NULL,
  controller_id TEXT NOT NULL,
  last_mutation_id INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(scope_hub, scope_space, controller_id)
);
CREATE TABLE IF NOT EXISTS sync_mutation_results(
  scope_hub TEXT NOT NULL,
  scope_space TEXT NOT NULL,
  controller_id TEXT NOT NULL,
  mutation_id INTEGER NOT NULL,
  result TEXT NOT NULL,
  created_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(scope_hub, scope_space, controller_id, mutation_id)
);`

func migrateSyncStateV25(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, syncStateDDL); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO sync_changes(kind, entity_id, chat_id, seq)
VALUES ('global', 'baseline', '', COALESCE((SELECT MAX(sequence) FROM events), 0))`)
	return err
}

func initSyncStateFreshTx(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, syncStateDDL); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO sync_changes(kind, entity_id, chat_id, seq)
VALUES ('global', 'baseline', '', 0)`)
	return err
}

func upsertSyncChangeTx(tx *sql.Tx, kind, entityID, chatID string, seq int64) error {
	_, err := tx.Exec(`INSERT INTO sync_changes(kind, entity_id, chat_id, seq) VALUES(?,?,?,?)
ON CONFLICT(kind, entity_id) DO UPDATE SET chat_id=excluded.chat_id, seq=MAX(sync_changes.seq, excluded.seq)`,
		kind, entityID, chatID, seq)
	if err != nil && strings.Contains(err.Error(), "no such table: sync_changes") {
		// Pre-v25 schema migrations (such as v6 title backfill) may call Event
		// before migration v25 creates sync_changes and stamps its baseline.
		return nil
	}
	return err
}

// recordSyncChangeTx maintains a bounded, non-expiring per-entity change
// watermark table so incremental overview pulls do not lose deltas when the
// sliding events ring prunes older high-frequency streaming entries.
func recordSyncChangeTx(tx *sql.Tx, seq int64, ev model.Event) error {
	if seq <= 0 || ev.Type == "session-runtime" {
		return nil
	}
	switch ev.Type {
	case "conversation-read", "conversation-cleared", "conversation-pinned":
		// These events cannot add/remove a topic or change its siblings.
		if ev.ChatID != "" && ev.SessionID != "" {
			return upsertSyncChangeTx(tx, "session", ev.SessionID, ev.ChatID, seq)
		}
	case "reset", "peer-visibility":
		if err := upsertSyncChangeTx(tx, "global", "visibility", "", seq); err != nil {
			return err
		}
	case "agents", "worktrees", "projects":
		if err := upsertSyncChangeTx(tx, "global", "agents", "", seq); err != nil {
			return err
		}
	case "automation-runs":
		if err := upsertSyncChangeTx(tx, "global", "attention", "", seq); err != nil {
			return err
		}
	}
	if ev.AgentID != "" {
		if err := upsertSyncChangeTx(tx, "global", "agents", "", seq); err != nil {
			return err
		}
	}
	if ev.ChatID != "" {
		if err := upsertSyncChangeTx(tx, "chat", ev.ChatID, ev.ChatID, seq); err != nil {
			return err
		}
		if ev.SessionID != "" {
			if err := upsertSyncChangeTx(tx, "session", ev.SessionID, ev.ChatID, seq); err != nil {
				return err
			}
		}
	}
	return nil
}

// SyncDelta summarizes bounded entity-level changes after a given cursor sequence.
type SyncDelta struct {
	OK              bool
	VisibilityReset bool
	AgentsDirty     bool
	AttentionDirty  bool
	ChangedChatIDs  map[string]struct{}
	ChatDirty       bool
}

// QuerySyncChangesSinceTx returns all entity-level changes strictly after
// afterSeq. OK is false when afterSeq predates the durable baseline, signaling
// that the caller must fall back to a full snapshot once.
func QuerySyncChangesSinceTx(ctx context.Context, q Queryer, afterSeq int64) (SyncDelta, error) {
	var baseline int64
	if err := q.QueryRowContext(ctx, `SELECT seq FROM sync_changes WHERE kind='global' AND entity_id='baseline'`).Scan(&baseline); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return SyncDelta{OK: false}, nil
		}
		return SyncDelta{}, err
	}
	if afterSeq < baseline {
		return SyncDelta{OK: false}, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT kind, entity_id, chat_id FROM sync_changes
WHERE seq > ? AND NOT (kind='global' AND entity_id='baseline')`, afterSeq)
	if err != nil {
		return SyncDelta{}, err
	}
	defer rows.Close()
	out := SyncDelta{
		OK:             true,
		ChangedChatIDs: map[string]struct{}{},
	}
	for rows.Next() {
		var kind, entityID, chatID string
		if err := rows.Scan(&kind, &entityID, &chatID); err != nil {
			return SyncDelta{}, err
		}
		switch kind {
		case "global":
			switch entityID {
			case "visibility":
				out.VisibilityReset = true
			case "agents":
				out.AgentsDirty = true
			case "attention":
				out.AttentionDirty = true
			}
		case "chat":
			out.ChatDirty = true
			if entityID != "" {
				out.ChangedChatIDs[entityID] = struct{}{}
			}
		case "session":
			if chatID != "" {
				out.ChangedChatIDs[chatID] = struct{}{}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return SyncDelta{}, err
	}
	return out, nil
}

// ApplyConversationSyncSeqTx stamps each conversation's durable entity change
// watermark (from sync_changes) in a single pass so clients can enforce
// monotonic per-entity state ordering across HTTP snapshots and realtime streams.
func ApplyConversationSyncSeqTx(ctx context.Context, q Queryer, conversations []model.Conversation) error {
	if len(conversations) == 0 {
		return nil
	}
	rows, err := q.QueryContext(ctx, `SELECT kind, entity_id, seq FROM sync_changes WHERE kind IN ('session','chat')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	sessionSeq := make(map[string]int64, len(conversations))
	chatSeq := make(map[string]int64, len(conversations))
	for rows.Next() {
		var kind, entityID string
		var seq int64
		if err := rows.Scan(&kind, &entityID, &seq); err != nil {
			return err
		}
		if kind == "session" {
			sessionSeq[entityID] = seq
		} else if kind == "chat" {
			chatSeq[entityID] = seq
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range conversations {
		seq := sessionSeq[conversations[i].ID]
		if cs := chatSeq[conversations[i].ChatID]; cs > seq {
			seq = cs
		}
		if seq > 0 {
			conversations[i].SyncSeq = seq
		}
	}
	return nil
}

func ClientLastMutationIDTx(ctx context.Context, q Queryer, scopeHub, scopeSpace, controllerID string) (int64, error) {
	if controllerID == "" {
		return 0, nil
	}
	var lastID int64
	err := q.QueryRowContext(ctx,
		`SELECT last_mutation_id FROM sync_clients WHERE scope_hub=? AND scope_space=? AND controller_id=?`,
		scopeHub, scopeSpace, controllerID,
	).Scan(&lastID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return lastID, err
}

func LoadSyncMutationResultTx(ctx context.Context, q Queryer, scopeHub, scopeSpace, controllerID string, mutationID int64) (model.SyncMutationResult, bool, error) {
	var raw string
	err := q.QueryRowContext(ctx,
		`SELECT result FROM sync_mutation_results WHERE scope_hub=? AND scope_space=? AND controller_id=? AND mutation_id=?`,
		scopeHub, scopeSpace, controllerID, mutationID,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return model.SyncMutationResult{}, false, nil
	}
	if err != nil {
		return model.SyncMutationResult{}, false, err
	}
	var out model.SyncMutationResult
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return model.SyncMutationResult{}, false, err
	}
	return out, true, nil
}

func RecordSyncMutationResultTx(ctx context.Context, tx *sql.Tx, scopeHub, scopeSpace, controllerID string, res model.SyncMutationResult) error {
	nowMs := time.Now().UnixMilli()
	_, err := tx.ExecContext(ctx,
		`INSERT OR REPLACE INTO sync_mutation_results(scope_hub, scope_space, controller_id, mutation_id, result, created_at)
VALUES(?,?,?,?,?,?)`,
		scopeHub, scopeSpace, controllerID, res.ID, JSON(res), nowMs,
	)
	return err
}

func AdvanceClientLastMutationIDTx(ctx context.Context, tx *sql.Tx, scopeHub, scopeSpace, controllerID string, lastID int64) error {
	if controllerID == "" || lastID <= 0 {
		return nil
	}
	nowMs := time.Now().UnixMilli()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sync_clients(scope_hub, scope_space, controller_id, last_mutation_id, updated_at)
VALUES(?,?,?,?,?)
ON CONFLICT(scope_hub, scope_space, controller_id) DO UPDATE SET
  last_mutation_id=MAX(sync_clients.last_mutation_id, excluded.last_mutation_id),
  updated_at=excluded.updated_at`,
		scopeHub, scopeSpace, controllerID, lastID, nowMs,
	); err != nil {
		return err
	}
	// Keep the latest 200 mutation receipts per controller so retries see cached
	// outcomes while bounding table size.
	_, err := tx.ExecContext(ctx,
		`DELETE FROM sync_mutation_results
WHERE scope_hub=?1 AND scope_space=?2 AND controller_id=?3
  AND mutation_id < COALESCE((
    SELECT mutation_id FROM sync_mutation_results
    WHERE scope_hub=?1 AND scope_space=?2 AND controller_id=?3
    ORDER BY mutation_id DESC LIMIT 1 OFFSET 200
  ), 0)`,
		scopeHub, scopeSpace, controllerID,
	)
	return err
}
