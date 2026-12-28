package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"lever/internal/model"
)

const (
	messageSearchIndexedFlag   = "message_search_indexed"
	messageSearchSchemaVersion = "2"

	defaultFTSPageSize        = 500
	maxGlobalFTSCandidates    = 10000
	boundedFallbackScanLimit  = 5000
	conversationFallbackLimit = 2000
)

// MessageSearchFilter scopes indexed message lookups across conversations.
type MessageSearchFilter struct {
	Query              string
	AgentID            string
	ChatID             string
	SessionID          string
	IncludeComparisons bool
	IncludeArchived    bool
	ExcludeRunID       string
	Kind               string // "", "main", "topic", "comparison"
	BeforePosition     int64
	Literal            bool // true for in-conversation literal find
}

// IndexedMessage is a single user or assistant text message extracted from a Run.
type IndexedMessage struct {
	RunID        string
	ChatID       string
	AgentID      string
	SessionID    string
	SessionKind  string
	ItemID       string
	Role         string
	Status       string
	CreatedAt    string
	ComparisonID string
	Position     int64
	Text         string
}

// SearchIndexStatus summarizes health checks of the message and note FTS5 indexes.
type SearchIndexStatus struct {
	OK           bool   `json:"ok"`
	MessageRows  int64  `json:"messageRows"`
	NoteRows     int64  `json:"noteRows"`
	IndexVersion string `json:"indexVersion"`
	Detail       string `json:"detail,omitempty"`
}

type runMessageRow struct {
	ordinal   int
	itemID    string
	role      string
	createdAt string
	text      string
}

type runSearchPayload struct {
	ID           string `json:"id"`
	SessionID    string `json:"sessionId"`
	ChatID       string `json:"chatId"`
	AgentID      string `json:"agentId"`
	ComparisonID string `json:"comparisonId"`
	Input        string `json:"input"`
	Status       string `json:"status"`
	Superseded   bool   `json:"superseded"`
	CreatedAt    string `json:"createdAt"`
	Items        []struct {
		ID      string `json:"id"`
		Kind    string `json:"kind"`
		Status  string `json:"status"`
		Text    string `json:"text"`
		Message *struct {
			Input     string `json:"input"`
			CreatedAt string `json:"createdAt"`
		} `json:"message"`
	} `json:"items"`
}

func searchableRunStatus(status string) bool {
	switch status {
	case "queued", "steering", "steered", "cancelled":
		return false
	default:
		return true
	}
}

func terminalRunStatus(status string) bool {
	switch status {
	case "completed", "failed", "interrupted", "paused":
		return true
	default:
		return false
	}
}

func searchableRun(run model.Run) bool {
	return !run.Superseded && searchableRunStatus(run.Status)
}

func extractRunMessages(run model.Run) []runMessageRow {
	var rows []runMessageRow
	add := func(itemID, role, createdAt, text string) {
		if strings.TrimSpace(text) != "" {
			rows = append(rows, runMessageRow{
				ordinal:   len(rows),
				itemID:    itemID,
				role:      role,
				createdAt: createdAt,
				text:      text,
			})
		}
	}
	terminal := terminalRunStatus(run.Status)
	add("", "user", run.CreatedAt, run.Input)
	for _, item := range run.Items {
		switch {
		case item.Kind == "user" && item.Message != nil && (item.Status == "completed" || (terminal && item.Status != "cancelled" && item.Status != "running")):
			createdAt := item.Message.CreatedAt
			if createdAt == "" {
				createdAt = run.CreatedAt
			}
			add(item.ID, "user", createdAt, item.Message.Input)
		case item.Kind == "text" && (item.Status == "completed" || (terminal && item.Status != "cancelled" && item.Status != "running")):
			add(item.ID, "assistant", run.CreatedAt, item.Text)
		}
	}
	return rows
}

func extractPayloadMessages(run runSearchPayload) []runMessageRow {
	var rows []runMessageRow
	add := func(itemID, role, createdAt, text string) {
		if strings.TrimSpace(text) != "" {
			rows = append(rows, runMessageRow{
				ordinal:   len(rows),
				itemID:    itemID,
				role:      role,
				createdAt: createdAt,
				text:      text,
			})
		}
	}
	terminal := terminalRunStatus(run.Status)
	add("", "user", run.CreatedAt, run.Input)
	for _, item := range run.Items {
		switch {
		case item.Kind == "user" && item.Message != nil && (item.Status == "completed" || (terminal && item.Status != "cancelled" && item.Status != "running")):
			createdAt := item.Message.CreatedAt
			if createdAt == "" {
				createdAt = run.CreatedAt
			}
			add(item.ID, "user", createdAt, item.Message.Input)
		case item.Kind == "text" && (item.Status == "completed" || (terminal && item.Status != "cancelled" && item.Status != "running")):
			add(item.ID, "assistant", run.CreatedAt, item.Text)
		}
	}
	return rows
}

func extractPayloadItemText(payload *runSearchPayload, itemID string) string {
	if payload == nil {
		return ""
	}
	if itemID == "" {
		return payload.Input
	}
	for i := range payload.Items {
		item := &payload.Items[i]
		if item.ID != itemID {
			continue
		}
		if item.Kind == "user" && item.Message != nil {
			return item.Message.Input
		}
		if item.Kind == "text" {
			return item.Text
		}
	}
	return ""
}

const messageSearchTriggersSQL = `
CREATE TRIGGER IF NOT EXISTS run_messages_ad AFTER DELETE ON run_messages BEGIN
  DELETE FROM run_messages_fts WHERE rowid = old.id;
END;
CREATE TRIGGER IF NOT EXISTS runs_bd_messages BEFORE DELETE ON runs BEGIN
  DELETE FROM run_messages WHERE run_id = old.id;
END;`

const messageSearchDDL = `
CREATE TABLE IF NOT EXISTS run_messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  session_id TEXT NOT NULL,
  chat_id TEXT NOT NULL,
  agent_id TEXT NOT NULL,
  position INTEGER NOT NULL,
  ordinal INTEGER NOT NULL,
  item_id TEXT NOT NULL DEFAULT '',
  role TEXT NOT NULL,
  status TEXT NOT NULL,
  created_at TEXT NOT NULL,
  comparison_id TEXT NOT NULL DEFAULT '',
  UNIQUE(run_id, ordinal)
);
CREATE INDEX IF NOT EXISTS run_messages_position ON run_messages(position DESC, ordinal DESC);
CREATE INDEX IF NOT EXISTS run_messages_agent_position ON run_messages(agent_id, position DESC, ordinal DESC);
CREATE INDEX IF NOT EXISTS run_messages_chat_position ON run_messages(chat_id, position DESC, ordinal DESC);
CREATE INDEX IF NOT EXISTS run_messages_session_position ON run_messages(session_id, position DESC, ordinal DESC);
CREATE INDEX IF NOT EXISTS comparison_sessions_chat ON sessions(json_extract(data,'$.comparison.chatId'))
  WHERE json_type(data,'$.comparison')='object';
CREATE VIRTUAL TABLE IF NOT EXISTS run_messages_fts USING fts5(
  terms,
  content='',
  contentless_delete=1,
  tokenize='unicode61 remove_diacritics 2'
);`

const messageSearchTuningSQL = `
INSERT INTO run_messages_fts(run_messages_fts, rank) SELECT 'hashsize', 4194304 WHERE NOT EXISTS (SELECT 1 FROM run_messages_fts_config WHERE k='hashsize' AND v=4194304);
INSERT INTO run_messages_fts(run_messages_fts, rank) SELECT 'automerge', 8 WHERE NOT EXISTS (SELECT 1 FROM run_messages_fts_config WHERE k='automerge' AND v=8);`

// initUnifiedSearchFreshTx initializes message and note search tables on a fresh database.
func initUnifiedSearchFreshTx(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, messageSearchDDL+messageSearchTriggersSQL+noteSearchDDL); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, messageSearchTuningSQL+noteSearchTuningSQL); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
		messageSearchIndexedFlag, messageSearchSchemaVersion)
	return err
}

// initMessageSearchV7Tx ensures the run_messages table exists for intermediate
// migrations (v7..v21); full FTS5 indexing runs once in migration v22.
func initMessageSearchV7Tx(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS run_messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  session_id TEXT NOT NULL,
  chat_id TEXT NOT NULL,
  agent_id TEXT NOT NULL,
  position INTEGER NOT NULL,
  ordinal INTEGER NOT NULL,
  item_id TEXT NOT NULL DEFAULT '',
  role TEXT NOT NULL,
  status TEXT NOT NULL,
  created_at TEXT NOT NULL,
  comparison_id TEXT NOT NULL DEFAULT '',
  UNIQUE(run_id, ordinal)
);
CREATE INDEX IF NOT EXISTS comparison_sessions_chat ON sessions(json_extract(data,'$.comparison.chatId'))
  WHERE json_type(data,'$.comparison')='object';`)
	return err
}

// migrateUnifiedSearchV22 rebuilds run_messages (dropping redundant text storage)
// and creates the unified contentless FTS5 indexes for messages and notes.
func migrateUnifiedSearchV22(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
DROP TRIGGER IF EXISTS run_messages_ai;
DROP TRIGGER IF EXISTS run_messages_ad;
DROP TRIGGER IF EXISTS run_messages_au;
DROP TRIGGER IF EXISTS runs_bd_messages;
DROP TABLE IF EXISTS run_messages_fts;
DROP TABLE IF EXISTS run_messages;`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, messageSearchDDL+noteSearchDDL); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, messageSearchTuningSQL+noteSearchTuningSQL); err != nil {
		return err
	}
	if err := backfillMessageSearchTx(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, messageSearchTriggersSQL); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
		messageSearchIndexedFlag, messageSearchSchemaVersion)
	return err
}

func backfillMessageSearchTx(ctx context.Context, tx *sql.Tx) error {
	msgStmt, err := tx.PrepareContext(ctx, `INSERT INTO run_messages(
  run_id, session_id, chat_id, agent_id, position, ordinal, item_id, role, status, created_at, comparison_id
) VALUES(?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer msgStmt.Close()

	ftsStmt, err := tx.PrepareContext(ctx, `INSERT INTO run_messages_fts(rowid, terms) VALUES(?,?)`)
	if err != nil {
		return err
	}
	defer ftsStmt.Close()

	type rawRow struct {
		sequence  int64
		position  int64
		runID     string
		sessionID string
		chatID    string
		agentID   string
		status    string
		data      string
	}
	const batchSize = 500
	var lastPos int64
	var lastSeq int64
	hasCursor := false
	for {
		var rows *sql.Rows
		if !hasCursor {
			rows, err = tx.QueryContext(ctx, `SELECT sequence, position, id, session_id, chat_id, agent_id, status, data
FROM runs
WHERE position IS NOT NULL AND status NOT IN ('queued','steering','steered','cancelled')
ORDER BY position ASC, sequence ASC
LIMIT ?`, batchSize)
		} else {
			rows, err = tx.QueryContext(ctx, `SELECT sequence, position, id, session_id, chat_id, agent_id, status, data
FROM runs
WHERE position IS NOT NULL AND status NOT IN ('queued','steering','steered','cancelled')
  AND (position > ? OR (position = ? AND sequence > ?))
ORDER BY position ASC, sequence ASC
LIMIT ?`, lastPos, lastPos, lastSeq, batchSize)
		}
		if err != nil {
			return err
		}
		var batch []rawRow
		for rows.Next() {
			var r rawRow
			if err := rows.Scan(&r.sequence, &r.position, &r.runID, &r.sessionID, &r.chatID, &r.agentID, &r.status, &r.data); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, r)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if len(batch) == 0 {
			break
		}
		for _, row := range batch {
			lastPos, lastSeq, hasCursor = row.position, row.sequence, true
			var payload runSearchPayload
			if err := json.Unmarshal([]byte(row.data), &payload); err != nil {
				return err
			}
			if payload.Superseded || !searchableRunStatus(row.status) {
				continue
			}
			payload.Status = row.status
			for _, msg := range extractPayloadMessages(payload) {
				res, err := msgStmt.Exec(
					row.runID, row.sessionID, row.chatID, row.agentID, row.position,
					msg.ordinal, msg.itemID, msg.role, row.status, msg.createdAt, payload.ComparisonID,
				)
				if err != nil {
					return err
				}
				rowID, err := res.LastInsertId()
				if err != nil {
					return err
				}
				if terms := TokenizeSearchText(msg.text); terms != "" {
					if _, err := ftsStmt.Exec(rowID, terms); err != nil {
						return err
					}
				}
			}
		}
		if len(batch) < batchSize {
			break
		}
	}
	return nil
}

// VerifySearchIndex checks FTS5 structural integrity and returns index counts.
func (s *Store) VerifySearchIndex(ctx context.Context) (SearchIndexStatus, error) {
	status := SearchIndexStatus{IndexVersion: messageSearchSchemaVersion}
	if s == nil || s.DB == nil {
		status.Detail = "database unavailable"
		return status, nil
	}
	db := s.ReadDB()
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM run_messages").Scan(&status.MessageRows); err != nil {
		status.Detail = err.Error()
		return status, err
	}
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM note_search_docs").Scan(&status.NoteRows); err != nil {
		status.Detail = err.Error()
		return status, err
	}
	if _, err := s.DB.ExecContext(ctx, "INSERT INTO run_messages_fts(run_messages_fts) VALUES('integrity-check')"); err != nil {
		status.Detail = fmt.Sprintf("run_messages_fts integrity-check failed: %v", err)
		return status, nil
	}
	if _, err := s.DB.ExecContext(ctx, "INSERT INTO note_search_fts(note_search_fts) VALUES('integrity-check')"); err != nil {
		status.Detail = fmt.Sprintf("note_search_fts integrity-check failed: %v", err)
		return status, nil
	}
	status.OK = true
	status.Detail = fmt.Sprintf("messages=%d notes=%d", status.MessageRows, status.NoteRows)
	return status, nil
}

// RebuildSearchIndex atomically clears and backfills run_messages and run_messages_fts.
func (s *Store) RebuildSearchIndex(ctx context.Context) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
DROP TRIGGER IF EXISTS run_messages_ad;
DROP TRIGGER IF EXISTS runs_bd_messages;
DELETE FROM run_messages;
INSERT INTO run_messages_fts(run_messages_fts) VALUES('delete-all');`); err != nil {
			return err
		}
		if err := backfillMessageSearchTx(ctx, tx); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, messageSearchTriggersSQL)
		return err
	})
}

func insertRunMessages(tx *sql.Tx, run model.Run, position int64, msgs []runMessageRow) error {
	for _, msg := range msgs {
		res, err := tx.Exec(`INSERT INTO run_messages(
  run_id, session_id, chat_id, agent_id, position, ordinal, item_id, role, status, created_at, comparison_id
) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			run.ID, run.SessionID, run.ChatID, run.AgentID, position,
			msg.ordinal, msg.itemID, msg.role, run.Status, msg.createdAt, run.ComparisonID,
		)
		if err != nil {
			return err
		}
		rowID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if terms := TokenizeSearchText(msg.text); terms != "" {
			if _, err := tx.Exec("INSERT INTO run_messages_fts(rowid, terms) VALUES(?,?)", rowID, terms); err != nil {
				return err
			}
		}
	}
	return nil
}

func syncRunMessages(tx *sql.Tx, previous, run model.Run) error {
	prevEligible := previous.Sequence != 0 && searchableRun(previous)
	nextEligible := searchableRun(run)
	if !prevEligible && !nextEligible {
		return nil
	}
	if !nextEligible {
		_, err := tx.Exec("DELETE FROM run_messages WHERE run_id=?", run.ID)
		return err
	}
	position := run.Sequence
	if position <= 0 {
		var pos sql.NullInt64
		if err := tx.QueryRow("SELECT position FROM runs WHERE id=?", run.ID).Scan(&pos); err != nil {
			return err
		}
		if !pos.Valid {
			_, err := tx.Exec("DELETE FROM run_messages WHERE run_id=?", run.ID)
			return err
		}
		position = pos.Int64
	}
	nextMsgs := extractRunMessages(run)
	if !prevEligible {
		if _, err := tx.Exec("DELETE FROM run_messages WHERE run_id=?", run.ID); err != nil {
			return err
		}
		return insertRunMessages(tx, run, position, nextMsgs)
	}
	prevMsgs := extractRunMessages(previous)
	metaChanged := previous.SessionID != run.SessionID ||
		previous.ChatID != run.ChatID ||
		previous.AgentID != run.AgentID ||
		previous.Sequence != position ||
		previous.Status != run.Status ||
		previous.ComparisonID != run.ComparisonID
	if slices.Equal(prevMsgs, nextMsgs) {
		if !metaChanged {
			return nil
		}
		// Metadata-only update: FTS5 rows stay untouched.
		_, err := tx.Exec(
			"UPDATE run_messages SET session_id=?, chat_id=?, agent_id=?, position=?, status=?, comparison_id=? WHERE run_id=?",
			run.SessionID, run.ChatID, run.AgentID, position, run.Status, run.ComparisonID, run.ID,
		)
		return err
	}
	if len(nextMsgs) > len(prevMsgs) && slices.Equal(prevMsgs, nextMsgs[:len(prevMsgs)]) {
		if metaChanged && len(prevMsgs) > 0 {
			if _, err := tx.Exec(
				"UPDATE run_messages SET session_id=?, chat_id=?, agent_id=?, position=?, status=?, comparison_id=? WHERE run_id=?",
				run.SessionID, run.ChatID, run.AgentID, position, run.Status, run.ComparisonID, run.ID,
			); err != nil {
				return err
			}
		}
		return insertRunMessages(tx, run, position, nextMsgs[len(prevMsgs):])
	}
	if _, err := tx.Exec("DELETE FROM run_messages WHERE run_id=?", run.ID); err != nil {
		return err
	}
	return insertRunMessages(tx, run, position, nextMsgs)
}

func deleteSupersededRunMessages(tx *sql.Tx, from model.Run) error {
	_, err := tx.Exec(`DELETE FROM run_messages WHERE run_id IN (
  SELECT id FROM runs WHERE session_id=? AND position>=? AND status IN ('completed','failed','interrupted','paused')
)`, from.SessionID, from.Sequence)
	return err
}

func appendKindClause(b *strings.Builder, kind string) {
	switch kind {
	case "main":
		b.WriteString(" AND s.kind='main'")
	case "topic":
		b.WriteString(" AND s.kind='topic' AND json_type(s.data,'$.comparison') IS NULL")
	case "comparison":
		b.WriteString(" AND json_type(s.data,'$.comparison')='object'")
	}
}

func comparisonSessionsForChat(ctx context.Context, q Queryer, chatID string) ([]string, error) {
	return scanStringColumn(ctx, q,
		`SELECT id FROM sessions WHERE json_type(data,'$.comparison')='object' AND json_extract(data,'$.comparison.chatId')=?`,
		chatID,
	)
}

func appendScopeClauses(b *strings.Builder, args *[]any, filter MessageSearchFilter, compSessions []string) {
	appendKindClause(b, filter.Kind)
	if !filter.IncludeArchived {
		b.WriteString(" AND json_extract(a.data,'$.archived') IS NOT 1")
	}
	if filter.AgentID != "" {
		b.WriteString(" AND c.agent_id=?")
		*args = append(*args, filter.AgentID)
	}
	if filter.SessionID != "" {
		b.WriteString(" AND m.session_id=?")
		*args = append(*args, filter.SessionID)
	}
	if filter.ChatID != "" {
		if !filter.IncludeComparisons || len(compSessions) == 0 {
			b.WriteString(" AND m.chat_id=?")
			*args = append(*args, filter.ChatID)
		} else {
			b.WriteString(" AND (m.chat_id=? OR m.session_id IN (")
			*args = append(*args, filter.ChatID)
			for i, id := range compSessions {
				if i > 0 {
					b.WriteByte(',')
				}
				b.WriteByte('?')
				*args = append(*args, id)
			}
			b.WriteString("))")
		}
	}
	if filter.ExcludeRunID != "" {
		b.WriteString(" AND m.run_id<>?")
		*args = append(*args, filter.ExcludeRunID)
	}
	if filter.BeforePosition > 0 {
		b.WriteString(" AND m.position<?")
		*args = append(*args, filter.BeforePosition)
	}
}

// WalkSearchableMessages streams candidate messages matching filter in newest-first
// order using the concurrent ReadDB pool and bounded FTS5 paging.
// When FTS5 returns zero candidates (e.g. pure punctuation or non-boundary
// mid-word ASCII substring), it falls back to a bounded scan of recent messages.
func (s *Store) WalkSearchableMessages(ctx context.Context, filter MessageSearchFilter, visit func(IndexedMessage) (bool, error)) error {
	db := s.ReadDB()
	parsed := ParseSearchQuery(filter.Query, filter.Literal)
	ftsQuery := BuildFTSMatch(parsed)

	var compSessions []string
	if filter.ChatID != "" && filter.IncludeComparisons && filter.Kind != "main" {
		var err error
		compSessions, err = comparisonSessionsForChat(ctx, db, filter.ChatID)
		if err != nil {
			return err
		}
	}

	if ftsQuery != "" {
		matchedAny, err := s.walkMessagesFTS(ctx, db, filter, compSessions, ftsQuery, visit)
		if err != nil || matchedAny {
			return err
		}
		// Zero FTS5 hits: fall back to a bounded recent scan so arbitrary
		// non-boundary substrings (e.g. "calhost" for "localhost") still resolve.
		return s.walkMessagesBoundedScan(ctx, db, filter, compSessions, visit)
	}
	return s.walkMessagesBoundedScan(ctx, db, filter, compSessions, visit)
}

func (s *Store) walkMessagesFTS(
	ctx context.Context,
	db *sql.DB,
	filter MessageSearchFilter,
	compSessions []string,
	ftsQuery string,
	visit func(IndexedMessage) (bool, error),
) (bool, error) {
	scoped := filter.AgentID != "" || filter.ChatID != "" || filter.SessionID != "" || filter.Kind != ""
	var (
		cursorRowID  int64
		cursorPos    int64
		cursorOrd    int
		hasCursor    bool
		scannedTotal int
		matchedAny   bool
	)

	for scannedTotal < maxGlobalFTSCandidates {
		if err := ctx.Err(); err != nil {
			return matchedAny, err
		}
		pageLimit := min(defaultFTSPageSize, maxGlobalFTSCandidates-scannedTotal)
		var sqlText strings.Builder
		var args []any

		if !scoped {
			// Global search: read FTS5 posting list backwards in docid order with a
			// strict LIMIT so hot keywords never materialize the full database.
			sqlText.WriteString(`WITH page AS MATERIALIZED (
  SELECT rowid AS id
  FROM run_messages_fts
  WHERE terms MATCH ?`)
			args = append(args, ftsQuery)
			if hasCursor {
				sqlText.WriteString(" AND rowid < ?")
				args = append(args, cursorRowID)
			}
			sqlText.WriteString(`
  ORDER BY rowid DESC
  LIMIT ?
)
SELECT m.id, m.run_id, m.chat_id, c.agent_id, m.session_id, s.kind, m.item_id, m.role, m.status, m.created_at, m.comparison_id, m.position,
  CASE WHEN m.item_id='' THEN COALESCE(json_extract(r.data,'$.input'),'') ELSE r.data END
FROM page
CROSS JOIN run_messages m ON m.id = page.id
JOIN runs r ON r.id = m.run_id
JOIN sessions s ON s.id = m.session_id
JOIN chats c ON c.id = m.chat_id
JOIN agents a ON a.id = c.agent_id
WHERE 1=1`)
			args = append(args, pageLimit)
			appendScopeClauses(&sqlText, &args, filter, compSessions)
			sqlText.WriteString(" ORDER BY m.position DESC, m.run_id DESC, m.ordinal DESC")
		} else {
			// Scoped search (agent/chat/session/kind): filter before LIMIT so older
			// scoped matches are never crowded out by newer unrelated hits.
			sqlText.WriteString(`SELECT m.id, m.run_id, m.chat_id, c.agent_id, m.session_id, s.kind, m.item_id, m.role, m.status, m.created_at, m.comparison_id, m.position,
  CASE WHEN m.item_id='' THEN COALESCE(json_extract(r.data,'$.input'),'') ELSE r.data END
FROM run_messages_fts f
JOIN run_messages m ON m.id = f.rowid
JOIN runs r ON r.id = m.run_id
JOIN sessions s ON s.id = m.session_id
JOIN chats c ON c.id = m.chat_id
JOIN agents a ON a.id = c.agent_id
WHERE f.terms MATCH ?`)
			args = append(args, ftsQuery)
			appendScopeClauses(&sqlText, &args, filter, compSessions)
			if hasCursor {
				sqlText.WriteString(" AND (m.position < ? OR (m.position = ? AND (m.ordinal < ? OR (m.ordinal = ? AND m.id < ?))))")
				args = append(args, cursorPos, cursorPos, cursorOrd, cursorOrd, cursorRowID)
			}
			sqlText.WriteString(" ORDER BY m.position DESC, m.ordinal DESC, m.id DESC LIMIT ?")
			args = append(args, pageLimit)
		}

		batch, minRowID, lastPos, lastOrd, lastID, rawCount, err := queryMessageBatch(ctx, db, sqlText.String(), args)
		if err != nil {
			return matchedAny, err
		}
		if rawCount == 0 {
			break
		}
		scannedTotal += rawCount
		for _, msg := range batch {
			matchedAny = true
			more, err := visit(msg)
			if err != nil {
				return matchedAny, err
			}
			if !more {
				return matchedAny, nil
			}
		}
		if rawCount < pageLimit {
			break
		}
		if !scoped {
			// Check the actual minimum rowid in the FTS page (even if some rows
			// in that page were filtered out by archived/beforePosition).
			var pageMin sql.NullInt64
			if hasCursor {
				_ = db.QueryRowContext(ctx, `SELECT MIN(id) FROM (SELECT rowid AS id FROM run_messages_fts WHERE terms MATCH ? AND rowid < ? ORDER BY rowid DESC LIMIT ?)`,
					ftsQuery, cursorRowID, pageLimit).Scan(&pageMin)
			} else {
				_ = db.QueryRowContext(ctx, `SELECT MIN(id) FROM (SELECT rowid AS id FROM run_messages_fts WHERE terms MATCH ? ORDER BY rowid DESC LIMIT ?)`,
					ftsQuery, pageLimit).Scan(&pageMin)
			}
			if !pageMin.Valid || (hasCursor && pageMin.Int64 >= cursorRowID) {
				if minRowID == 0 || (hasCursor && minRowID >= cursorRowID) {
					break
				}
				cursorRowID = minRowID
			} else {
				cursorRowID = pageMin.Int64
			}
		} else {
			cursorPos, cursorOrd, cursorRowID = lastPos, lastOrd, lastID
		}
		hasCursor = true
	}
	return matchedAny, nil
}

func (s *Store) walkMessagesBoundedScan(
	ctx context.Context,
	db *sql.DB,
	filter MessageSearchFilter,
	compSessions []string,
	visit func(IndexedMessage) (bool, error),
) error {
	var sqlText strings.Builder
	var args []any
	sqlText.WriteString(`SELECT m.id, m.run_id, m.chat_id, c.agent_id, m.session_id, s.kind, m.item_id, m.role, m.status, m.created_at, m.comparison_id, m.position,
  CASE WHEN m.item_id='' THEN COALESCE(json_extract(r.data,'$.input'),'') ELSE r.data END
FROM run_messages m
JOIN runs r ON r.id = m.run_id
JOIN sessions s ON s.id = m.session_id
JOIN chats c ON c.id = m.chat_id
JOIN agents a ON a.id = c.agent_id
WHERE 1=1`)
	appendScopeClauses(&sqlText, &args, filter, compSessions)
	sqlText.WriteString(" ORDER BY m.position DESC, m.ordinal DESC LIMIT ?")
	args = append(args, boundedFallbackScanLimit)

	batch, _, _, _, _, _, err := queryMessageBatch(ctx, db, sqlText.String(), args)
	if err != nil {
		return err
	}
	for _, msg := range batch {
		more, err := visit(msg)
		if !more || err != nil {
			return err
		}
	}
	return nil
}

func queryMessageBatch(
	ctx context.Context,
	q Queryer,
	query string,
	args []any,
) (batch []IndexedMessage, minRowID int64, lastPos int64, lastOrd int, lastID int64, rawCount int, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, 0, 0, 0, 0, err
	}
	defer rows.Close()

	payloadCache := map[string]*runSearchPayload{}
	for rows.Next() {
		var (
			rowID   int64
			msg     IndexedMessage
			rawText string
		)
		if err := rows.Scan(
			&rowID, &msg.RunID, &msg.ChatID, &msg.AgentID, &msg.SessionID, &msg.SessionKind,
			&msg.ItemID, &msg.Role, &msg.Status, &msg.CreatedAt, &msg.ComparisonID, &msg.Position,
			&rawText,
		); err != nil {
			return nil, 0, 0, 0, 0, 0, err
		}
		rawCount++
		if minRowID == 0 || rowID < minRowID {
			minRowID = rowID
		}
		lastPos, lastID = msg.Position, rowID
		if msg.ItemID == "" {
			msg.Text = rawText
		} else {
			payload, ok := payloadCache[msg.RunID]
			if !ok {
				var p runSearchPayload
				if json.Unmarshal([]byte(rawText), &p) == nil {
					payload = &p
				}
				payloadCache[msg.RunID] = payload
			}
			msg.Text = extractPayloadItemText(payload, msg.ItemID)
		}
		if strings.TrimSpace(msg.Text) == "" {
			continue
		}
		batch = append(batch, msg)
	}
	return batch, minRowID, lastPos, lastOrd, lastID, rawCount, rows.Err()
}

// SessionFindCandidateSet holds the candidate items for in-session text find.
type SessionFindCandidateSet struct {
	Source     *model.TopicSource
	FirstRunID string
	Runs       []model.Run
}

// ChatFindCandidate holds a single Main Chat timeline candidate for in-chat text find.
type ChatFindCandidate struct {
	Position    int64
	Kind        string // "main", "topic", "comparison"
	Run         *model.Run
	PreviewRuns []model.Run
	ReplyCount  int
	Comparison  *model.Comparison
	CompRuns    []model.Run
}

func scanStringColumn(ctx context.Context, q Queryer, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func loadRunsByID(ctx context.Context, q Queryer, ids []string, extraWhere string) ([]model.Run, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	type positionedRun struct {
		pos int64
		run model.Run
	}
	var all []positionedRun
	const chunk = 200
	for start := 0; start < len(ids); start += chunk {
		batch := ids[start:min(start+chunk, len(ids))]
		var b strings.Builder
		b.WriteString("SELECT position, data FROM runs WHERE id IN (")
		args := make([]any, 0, len(batch))
		for i, id := range batch {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('?')
			args = append(args, id)
		}
		b.WriteString(") AND position IS NOT NULL")
		if extraWhere != "" {
			b.WriteString(" AND ")
			b.WriteString(extraWhere)
		}
		rows, err := q.QueryContext(ctx, b.String(), args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var pos int64
			var raw string
			if err := rows.Scan(&pos, &raw); err != nil {
				rows.Close()
				return nil, err
			}
			var run model.Run
			if err := json.Unmarshal([]byte(raw), &run); err != nil {
				rows.Close()
				return nil, err
			}
			all = append(all, positionedRun{pos: pos, run: run})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(all, func(a, b positionedRun) int {
		if d := cmp.Compare(a.pos, b.pos); d != 0 {
			return d
		}
		return cmp.Compare(a.run.ID, b.run.ID)
	})
	runs := make([]model.Run, len(all))
	for i, item := range all {
		runs[i] = item.run
	}
	return runs, nil
}

// SessionFindCandidates returns chronological candidate runs (plus optional TopicSource)
// for in-conversation search inside a single session.
func (s *Store) SessionFindCandidates(ctx context.Context, sessionID, query string) (SessionFindCandidateSet, error) {
	var out SessionFindCandidateSet
	tx, err := s.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()

	session, err := Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if session.SourceRunID != "" {
		source, err := ReadTopicSource(ctx, tx, session)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
		out.Source = source
		var firstID string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM runs
WHERE session_id=? AND position IS NOT NULL AND status NOT IN ('queued','steering','steered','cancelled')
ORDER BY position ASC LIMIT 1`, sessionID).Scan(&firstID); err == nil {
			out.FirstRunID = firstID
		} else if !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
	}

	parsed := ParseSearchQuery(query, true)
	ftsQuery := BuildFTSMatch(parsed)
	var indexedIDs []string
	if ftsQuery != "" {
		indexedIDs, err = scanStringColumn(ctx, tx, `SELECT DISTINCT m.run_id
FROM run_messages_fts f
JOIN run_messages m ON m.id = f.rowid
WHERE f.terms MATCH ? AND m.session_id=?`, ftsQuery, sessionID)
		if err != nil {
			return out, err
		}
	}
	// Literal find fallback: if FTS5 had no tokens (e.g. "->") or returned 0 hits
	// (e.g. non-boundary substring like "calhost"), scan this session's recent runs.
	if ftsQuery == "" || len(indexedIDs) == 0 {
		indexedIDs, err = scanStringColumn(ctx, tx, `SELECT id FROM runs
WHERE session_id=? AND position IS NOT NULL AND status NOT IN ('queued','steering','steered','cancelled')
ORDER BY position DESC LIMIT ?`, sessionID, conversationFallbackLimit)
		if err != nil {
			return out, err
		}
	}

	liveIDs, err := scanStringColumn(ctx, tx, `SELECT id FROM runs
WHERE session_id=? AND position IS NOT NULL AND (
  status IN ('starting','running','waiting_user','paused')
  OR (status='queued' AND position=(SELECT MIN(position) FROM runs WHERE session_id=? AND status NOT IN ('steering','steered','cancelled')))
)`, sessionID, sessionID)
	if err != nil {
		return out, err
	}
	seen := make(map[string]bool, len(indexedIDs)+len(liveIDs))
	candidateIDs := make([]string, 0, len(indexedIDs)+len(liveIDs))
	for _, id := range indexedIDs {
		if !seen[id] {
			seen[id] = true
			candidateIDs = append(candidateIDs, id)
		}
	}
	for _, id := range liveIDs {
		if !seen[id] {
			seen[id] = true
			candidateIDs = append(candidateIDs, id)
		}
	}
	runs, err := loadRunsByID(ctx, tx, candidateIDs, "status NOT IN ('steering','steered','cancelled')")
	if err != nil {
		return out, err
	}
	s.LiveText.overlayRuns(runs)
	out.Runs = runs
	return out, nil
}

// ChatFindCandidates returns chronological candidate timeline entries (main runs,
// topic cards, and comparisons) for in-conversation search on a Chat's main timeline.
func (s *Store) ChatFindCandidates(ctx context.Context, chatID, query string) ([]ChatFindCandidate, error) {
	tx, err := s.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, "SELECT 1 FROM chats WHERE id=?", chatID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}

	parsed := ParseSearchQuery(query, true)
	ftsQuery := BuildFTSMatch(parsed)
	var candidates []ChatFindCandidate

	// 1. Main timeline runs.
	var mainIndexedIDs []string
	if ftsQuery != "" {
		mainIndexedIDs, err = scanStringColumn(ctx, tx, `SELECT DISTINCT m.run_id
FROM run_messages_fts f
JOIN run_messages m ON m.id = f.rowid
JOIN sessions s ON s.id = m.session_id
WHERE f.terms MATCH ? AND m.chat_id=? AND s.kind='main'`, ftsQuery, chatID)
		if err != nil {
			return nil, err
		}
	}
	if ftsQuery == "" || len(mainIndexedIDs) == 0 {
		mainIndexedIDs, err = scanStringColumn(ctx, tx, `SELECT r.id
FROM runs r JOIN sessions s ON s.id = r.session_id
WHERE r.chat_id=? AND s.kind='main' AND r.position IS NOT NULL
  AND r.status NOT IN ('queued','steering','steered','cancelled')
ORDER BY r.position DESC LIMIT ?`, chatID, conversationFallbackLimit)
		if err != nil {
			return nil, err
		}
	}
	mainLiveIDs, err := scanStringColumn(ctx, tx, `SELECT r.id
FROM runs r JOIN sessions s ON s.id = r.session_id
WHERE r.chat_id=? AND s.kind='main' AND r.position IS NOT NULL
  AND r.status IN ('starting','running','waiting_user','paused')`, chatID)
	if err != nil {
		return nil, err
	}
	seenMain := make(map[string]bool, len(mainIndexedIDs)+len(mainLiveIDs))
	mainIDs := make([]string, 0, len(mainIndexedIDs)+len(mainLiveIDs))
	for _, id := range append(mainIndexedIDs, mainLiveIDs...) {
		if !seenMain[id] {
			seenMain[id] = true
			mainIDs = append(mainIDs, id)
		}
	}
	mainRuns, err := loadRunsByID(ctx, tx, mainIDs, "status NOT IN ('queued','steering','steered','cancelled')")
	if err != nil {
		return nil, err
	}
	s.LiveText.overlayRuns(mainRuns)
	for i := range mainRuns {
		run := mainRuns[i]
		if run.Superseded {
			continue
		}
		candidates = append(candidates, ChatFindCandidate{
			Position: run.Sequence,
			Kind:     "main",
			Run:      &run,
		})
	}

	// 2. Topic cards shown on the Main Chat timeline (excluding topics branched
	// from a main turn via sourceRunId and comparison local sessions).
	const topicTimelineCond = ` AND m.chat_id=? AND s.kind='topic'
  AND json_extract(s.data,'$.sourceRunId') IS NULL
  AND COALESCE(json_extract(s.data,'$.comparison.chatId'),'')!=m.chat_id`
	var topicIndexedIDs []string
	if ftsQuery != "" {
		topicIndexedIDs, err = scanStringColumn(ctx, tx, `SELECT DISTINCT m.session_id
FROM run_messages_fts f
JOIN run_messages m ON m.id = f.rowid
JOIN sessions s ON s.id = m.session_id
WHERE f.terms MATCH ?`+topicTimelineCond, ftsQuery, chatID)
		if err != nil {
			return nil, err
		}
	}
	if ftsQuery == "" || len(topicIndexedIDs) == 0 {
		topicIndexedIDs, err = scanStringColumn(ctx, tx, `SELECT DISTINCT m.session_id
FROM run_messages m
JOIN sessions s ON s.id = m.session_id
WHERE 1=1`+topicTimelineCond+` ORDER BY m.position DESC LIMIT ?`, chatID, conversationFallbackLimit)
		if err != nil {
			return nil, err
		}
	}
	topicLiveIDs, err := scanStringColumn(ctx, tx, `SELECT DISTINCT r.session_id
FROM runs r JOIN sessions s ON s.id = r.session_id
WHERE r.chat_id=? AND s.kind='topic' AND r.position IS NOT NULL
  AND json_extract(s.data,'$.sourceRunId') IS NULL
  AND COALESCE(json_extract(s.data,'$.comparison.chatId'),'')!=r.chat_id
  AND (r.status IN ('starting','running','waiting_user','paused')
    OR (r.status='queued' AND r.position=(SELECT MIN(position) FROM runs WHERE session_id=s.id AND status NOT IN ('steering','steered','cancelled'))))`, chatID)
	if err != nil {
		return nil, err
	}
	seenTopics := make(map[string]bool, len(topicIndexedIDs)+len(topicLiveIDs))
	for _, sessionID := range append(topicIndexedIDs, topicLiveIDs...) {
		if seenTopics[sessionID] {
			continue
		}
		seenTopics[sessionID] = true
		root, err := Get[model.Run](ctx, tx, `SELECT data FROM runs
WHERE session_id=? AND position IS NOT NULL AND status NOT IN ('steering','steered','cancelled')
ORDER BY position ASC LIMIT 1`, sessionID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s.LiveText.Overlay(&root)
		var replyCount int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*)-1 FROM runs
WHERE session_id=? AND position IS NOT NULL AND status NOT IN ('queued','steering','steered','cancelled')`, sessionID).Scan(&replyCount); err != nil {
			return nil, err
		}
		replyCount = max(0, replyCount)
		preview, err := List[model.Run](ctx, tx, `SELECT data FROM runs
WHERE session_id=? AND position IS NOT NULL AND status NOT IN ('queued','steering','steered','cancelled')
ORDER BY position DESC LIMIT 5`, sessionID)
		if err != nil {
			return nil, err
		}
		s.LiveText.overlayRuns(preview)
		candidates = append(candidates, ChatFindCandidate{
			Position:    root.Sequence,
			Kind:        "topic",
			Run:         &root,
			PreviewRuns: preview,
			ReplyCount:  replyCount,
		})
	}

	// 3. Comparisons on the Main Chat timeline.
	compRows, err := tx.QueryContext(ctx, "SELECT position, data FROM comparisons WHERE chat_id=? ORDER BY position ASC", chatID)
	if err != nil {
		return nil, err
	}
	type compEntry struct {
		pos  int64
		comp model.Comparison
	}
	var comps []compEntry
	for compRows.Next() {
		var pos int64
		var raw string
		if err := compRows.Scan(&pos, &raw); err != nil {
			compRows.Close()
			return nil, err
		}
		var comp model.Comparison
		if err := json.Unmarshal([]byte(raw), &comp); err != nil {
			compRows.Close()
			return nil, err
		}
		comps = append(comps, compEntry{pos: pos, comp: comp})
	}
	if err := compRows.Err(); err != nil {
		compRows.Close()
		return nil, err
	}
	if err := compRows.Close(); err != nil {
		return nil, err
	}
	for i := range comps {
		comp := comps[i].comp
		compRuns := make([]model.Run, 0, len(comp.SessionIDs))
		for _, sid := range comp.SessionIDs {
			run, err := Get[model.Run](ctx, tx, `SELECT data FROM runs
WHERE session_id=? AND json_extract(data,'$.comparisonId')=? ORDER BY sequence DESC LIMIT 1`, sid, comp.ID)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, err
			}
			s.LiveText.Overlay(&run)
			compRuns = append(compRuns, run)
		}
		candidates = append(candidates, ChatFindCandidate{
			Position:   comps[i].pos,
			Kind:       "comparison",
			Comparison: &comp,
			CompRuns:   compRuns,
		})
	}

	slices.SortFunc(candidates, func(a, b ChatFindCandidate) int {
		return cmp.Compare(a.Position, b.Position)
	})
	return candidates, nil
}
