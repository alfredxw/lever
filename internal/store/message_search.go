package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"lever/internal/model"
)

const messageSearchIndexedFlag = "message_search_indexed"

// MessageSearchFilter scopes indexed message lookups across conversations.
type MessageSearchFilter struct {
	Query              string
	AgentID            string
	ChatID             string
	SessionID          string
	IncludeComparisons bool
	ExcludeRunID       string
	Kind               string // "", "main", "topic", "comparison"
}

// IndexedMessage is a single user or assistant text message extracted from a Run.
type IndexedMessage struct {
	RunID        string
	ChatID       string
	SessionID    string
	SessionKind  string
	ItemID       string
	Role         string
	Status       string
	CreatedAt    string
	ComparisonID string
	Text         string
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
	add("", "user", run.CreatedAt, run.Input)
	for _, item := range run.Items {
		switch {
		case item.Kind == "user" && item.Message != nil && item.Status == "completed":
			createdAt := item.Message.CreatedAt
			if createdAt == "" {
				createdAt = run.CreatedAt
			}
			add(item.ID, "user", createdAt, item.Message.Input)
		case item.Kind == "text" && item.Status == "completed":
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
	add("", "user", run.CreatedAt, run.Input)
	for _, item := range run.Items {
		switch {
		case item.Kind == "user" && item.Message != nil && item.Status == "completed":
			createdAt := item.Message.CreatedAt
			if createdAt == "" {
				createdAt = run.CreatedAt
			}
			add(item.ID, "user", createdAt, item.Message.Input)
		case item.Kind == "text" && item.Status == "completed":
			add(item.ID, "assistant", run.CreatedAt, item.Text)
		}
	}
	return rows
}

const messageSearchTriggersSQL = `
CREATE TRIGGER IF NOT EXISTS run_messages_ai AFTER INSERT ON run_messages BEGIN
  INSERT INTO run_messages_fts(rowid, text) VALUES (new.id, new.text);
END;
CREATE TRIGGER IF NOT EXISTS run_messages_ad AFTER DELETE ON run_messages BEGIN
  INSERT INTO run_messages_fts(run_messages_fts, rowid, text) VALUES ('delete', old.id, old.text);
END;
CREATE TRIGGER IF NOT EXISTS run_messages_au AFTER UPDATE OF text ON run_messages BEGIN
  INSERT INTO run_messages_fts(run_messages_fts, rowid, text) VALUES ('delete', old.id, old.text);
  INSERT INTO run_messages_fts(rowid, text) VALUES (new.id, new.text);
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
  text TEXT NOT NULL,
  UNIQUE(run_id, ordinal)
);
CREATE INDEX IF NOT EXISTS run_messages_position ON run_messages(position DESC, ordinal DESC);
CREATE INDEX IF NOT EXISTS run_messages_agent_position ON run_messages(agent_id, position DESC, ordinal DESC);
CREATE INDEX IF NOT EXISTS run_messages_chat_position ON run_messages(chat_id, position DESC, ordinal DESC);
CREATE INDEX IF NOT EXISTS run_messages_session_position ON run_messages(session_id, position DESC, ordinal DESC);
CREATE INDEX IF NOT EXISTS comparison_sessions_chat ON sessions(json_extract(data,'$.comparison.chatId'))
  WHERE json_type(data,'$.comparison')='object';
CREATE VIRTUAL TABLE IF NOT EXISTS run_messages_fts USING fts5(
  text,
  content='run_messages',
  content_rowid='id',
  tokenize='trigram'
);`

func initMessageSearchTx(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, messageSearchDDL); err != nil {
		return err
	}
	var done string
	if err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", messageSearchIndexedFlag).Scan(&done); err == nil && done == "1" {
		_, err := tx.ExecContext(ctx, messageSearchTriggersSQL)
		return err
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	// Drop triggers before bulk backfill so FTS5 is built in a single compact
	// rebuild pass instead of per-row segment merges.
	if _, err := tx.ExecContext(ctx, `
DROP TRIGGER IF EXISTS run_messages_ai;
DROP TRIGGER IF EXISTS run_messages_ad;
DROP TRIGGER IF EXISTS run_messages_au;
DROP TRIGGER IF EXISTS runs_bd_messages;
DELETE FROM run_messages;`); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO run_messages(
  run_id, session_id, chat_id, agent_id, position, ordinal, item_id, role, status, created_at, comparison_id, text
) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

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
	const batchSize = 200
	var lastSeq int64
	for {
		rows, err := tx.QueryContext(ctx, `SELECT sequence, position, id, session_id, chat_id, agent_id, status, data
FROM runs
WHERE sequence > ? AND position IS NOT NULL AND status NOT IN ('queued','steering','steered','cancelled')
ORDER BY sequence ASC
LIMIT ?`, lastSeq, batchSize)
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
			lastSeq = row.sequence
			var payload runSearchPayload
			if err := json.Unmarshal([]byte(row.data), &payload); err != nil {
				return err
			}
			if payload.Superseded || !searchableRunStatus(row.status) {
				continue
			}
			for _, msg := range extractPayloadMessages(payload) {
				if _, err := stmt.Exec(
					row.runID, row.sessionID, row.chatID, row.agentID, row.position,
					msg.ordinal, msg.itemID, msg.role, row.status, msg.createdAt, payload.ComparisonID, msg.text,
				); err != nil {
					return err
				}
			}
		}
		if len(batch) < batchSize {
			break
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO run_messages_fts(run_messages_fts) VALUES('rebuild')`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, messageSearchTriggersSQL); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,'1') ON CONFLICT(key) DO UPDATE SET value='1'", messageSearchIndexedFlag)
	return err
}

func insertRunMessages(tx *sql.Tx, run model.Run, position int64, msgs []runMessageRow) error {
	for _, msg := range msgs {
		if _, err := tx.Exec(`INSERT INTO run_messages(
  run_id, session_id, chat_id, agent_id, position, ordinal, item_id, role, status, created_at, comparison_id, text
) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			run.ID, run.SessionID, run.ChatID, run.AgentID, position,
			msg.ordinal, msg.itemID, msg.role, run.Status, msg.createdAt, run.ComparisonID, msg.text,
		); err != nil {
			return err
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
		// Does not modify text, so run_messages_au does not touch FTS5.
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

func ftsTrigramPhrase(query string) string {
	return `"` + strings.ReplaceAll(query, `"`, `""`) + `"`
}

func hasNonASCIICasedRune(s string) bool {
	for _, r := range s {
		if r >= utf8.RuneSelf && (unicode.ToLower(r) != r || unicode.ToUpper(r) != r) {
			return true
		}
	}
	return false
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

// WalkSearchableMessages streams candidate messages matching filter in newest-first
// conversation order using the concurrent ReadDB pool and FTS5 trigram index.
func (s *Store) WalkSearchableMessages(ctx context.Context, filter MessageSearchFilter, visit func(IndexedMessage) (bool, error)) error {
	db := s.ReadDB()
	query := filter.Query
	useFTS := utf8.RuneCountInString(query) >= 3 && !strings.ContainsRune(query, 0)

	var sqlText strings.Builder
	var args []any
	if useFTS {
		sqlText.WriteString(`WITH hits AS MATERIALIZED (
  SELECT m.id
  FROM run_messages_fts f
  JOIN run_messages m ON m.id = f.rowid
  JOIN sessions s ON s.id = m.session_id
  WHERE f.text MATCH ?`)
		args = append(args, ftsTrigramPhrase(query))
		appendKindClause(&sqlText, filter.Kind)
		if filter.AgentID != "" {
			sqlText.WriteString(" AND m.agent_id=?")
			args = append(args, filter.AgentID)
		}
		if filter.SessionID != "" {
			sqlText.WriteString(" AND m.session_id=?")
			args = append(args, filter.SessionID)
		}
		if filter.ChatID != "" {
			if filter.IncludeComparisons {
				sqlText.WriteString(" AND (m.chat_id=? OR (json_type(s.data,'$.comparison')='object' AND json_extract(s.data,'$.comparison.chatId')=?))")
				args = append(args, filter.ChatID, filter.ChatID)
			} else {
				sqlText.WriteString(" AND m.chat_id=?")
				args = append(args, filter.ChatID)
			}
		}
		if filter.ExcludeRunID != "" {
			sqlText.WriteString(" AND m.run_id<>?")
			args = append(args, filter.ExcludeRunID)
		}
		sqlText.WriteString(`
  ORDER BY m.position DESC, m.run_id DESC, m.ordinal DESC
)
SELECT m.run_id, m.chat_id, m.session_id, s.kind, m.item_id, m.role, m.status, m.created_at, m.comparison_id, m.text
FROM hits
CROSS JOIN run_messages m ON m.id = hits.id
CROSS JOIN sessions s ON s.id = m.session_id`)
	} else {
		var compSessions []string
		if filter.ChatID != "" && filter.IncludeComparisons && filter.Kind != "main" {
			cRows, err := db.QueryContext(ctx,
				`SELECT id FROM sessions WHERE json_type(data,'$.comparison')='object' AND json_extract(data,'$.comparison.chatId')=?`,
				filter.ChatID,
			)
			if err != nil {
				return err
			}
			for cRows.Next() {
				var id string
				if err := cRows.Scan(&id); err != nil {
					cRows.Close()
					return err
				}
				compSessions = append(compSessions, id)
			}
			if err := cRows.Err(); err != nil {
				cRows.Close()
				return err
			}
			if err := cRows.Close(); err != nil {
				return err
			}
		}
		sqlText.WriteString(`SELECT m.run_id, m.chat_id, m.session_id, s.kind, m.item_id, m.role, m.status, m.created_at, m.comparison_id, m.text
FROM run_messages m
JOIN sessions s ON s.id = m.session_id
WHERE 1=1`)
		appendKindClause(&sqlText, filter.Kind)
		if filter.AgentID != "" {
			sqlText.WriteString(" AND m.agent_id=?")
			args = append(args, filter.AgentID)
		}
		if filter.SessionID != "" {
			sqlText.WriteString(" AND m.session_id=?")
			args = append(args, filter.SessionID)
		}
		if filter.ChatID != "" {
			if len(compSessions) == 0 {
				sqlText.WriteString(" AND m.chat_id=?")
				args = append(args, filter.ChatID)
			} else {
				sqlText.WriteString(" AND (m.chat_id=? OR m.session_id IN (")
				args = append(args, filter.ChatID)
				for i, id := range compSessions {
					if i > 0 {
						sqlText.WriteByte(',')
					}
					sqlText.WriteByte('?')
					args = append(args, id)
				}
				sqlText.WriteString("))")
			}
		}
		if filter.ExcludeRunID != "" {
			sqlText.WriteString(" AND m.run_id<>?")
			args = append(args, filter.ExcludeRunID)
		}
		if query != "" && !strings.ContainsRune(query, 0) && !hasNonASCIICasedRune(query) {
			if strings.ToLower(query) == strings.ToUpper(query) {
				sqlText.WriteString(" AND instr(m.text, ?) > 0")
				args = append(args, query)
			} else {
				sqlText.WriteString(" AND instr(lower(m.text), ?) > 0")
				args = append(args, strings.ToLower(query))
			}
		}
		sqlText.WriteString(" ORDER BY m.position DESC, m.ordinal DESC")
	}

	rows, err := db.QueryContext(ctx, sqlText.String(), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var msg IndexedMessage
		if err := rows.Scan(
			&msg.RunID, &msg.ChatID, &msg.SessionID, &msg.SessionKind,
			&msg.ItemID, &msg.Role, &msg.Status, &msg.CreatedAt, &msg.ComparisonID, &msg.Text,
		); err != nil {
			return err
		}
		more, err := visit(msg)
		if !more || err != nil {
			return err
		}
	}
	return rows.Err()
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

func appendShortTextFilter(b *strings.Builder, args *[]any, query string) {
	if query == "" || strings.ContainsRune(query, 0) || hasNonASCIICasedRune(query) {
		return
	}
	if strings.ToLower(query) == strings.ToUpper(query) {
		b.WriteString(" AND instr(m.text, ?) > 0")
		*args = append(*args, query)
	} else {
		b.WriteString(" AND instr(lower(m.text), ?) > 0")
		*args = append(*args, strings.ToLower(query))
	}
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

	useFTS := utf8.RuneCountInString(query) >= 3 && !strings.ContainsRune(query, 0)
	var b strings.Builder
	var args []any
	if useFTS {
		b.WriteString(`SELECT DISTINCT m.run_id
FROM run_messages_fts f
JOIN run_messages m ON m.id = f.rowid
WHERE f.text MATCH ? AND m.session_id=?`)
		args = append(args, ftsTrigramPhrase(query), sessionID)
	} else {
		b.WriteString(`SELECT DISTINCT m.run_id
FROM run_messages m
WHERE m.session_id=?`)
		args = append(args, sessionID)
		appendShortTextFilter(&b, &args, query)
	}
	indexedIDs, err := scanStringColumn(ctx, tx, b.String(), args...)
	if err != nil {
		return out, err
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

	useFTS := utf8.RuneCountInString(query) >= 3 && !strings.ContainsRune(query, 0)
	var candidates []ChatFindCandidate

	// 1. Main timeline runs.
	var mainSQL strings.Builder
	var mainArgs []any
	if useFTS {
		mainSQL.WriteString(`SELECT DISTINCT m.run_id
FROM run_messages_fts f
JOIN run_messages m ON m.id = f.rowid
JOIN sessions s ON s.id = m.session_id
WHERE f.text MATCH ? AND m.chat_id=? AND s.kind='main'`)
		mainArgs = append(mainArgs, ftsTrigramPhrase(query), chatID)
	} else {
		mainSQL.WriteString(`SELECT DISTINCT m.run_id
FROM run_messages m
JOIN sessions s ON s.id = m.session_id
WHERE m.chat_id=? AND s.kind='main'`)
		mainArgs = append(mainArgs, chatID)
		appendShortTextFilter(&mainSQL, &mainArgs, query)
	}
	mainIndexedIDs, err := scanStringColumn(ctx, tx, mainSQL.String(), mainArgs...)
	if err != nil {
		return nil, err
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
	var topicSQL strings.Builder
	var topicArgs []any
	const topicTimelineCond = ` AND m.chat_id=? AND s.kind='topic'
  AND json_extract(s.data,'$.sourceRunId') IS NULL
  AND COALESCE(json_extract(s.data,'$.comparison.chatId'),'')!=m.chat_id`
	if useFTS {
		topicSQL.WriteString(`SELECT DISTINCT m.session_id
FROM run_messages_fts f
JOIN run_messages m ON m.id = f.rowid
JOIN sessions s ON s.id = m.session_id
WHERE f.text MATCH ?` + topicTimelineCond)
		topicArgs = append(topicArgs, ftsTrigramPhrase(query), chatID)
	} else {
		topicSQL.WriteString(`SELECT DISTINCT m.session_id
FROM run_messages m
JOIN sessions s ON s.id = m.session_id
WHERE 1=1` + topicTimelineCond)
		topicArgs = append(topicArgs, chatID)
		appendShortTextFilter(&topicSQL, &topicArgs, query)
	}
	topicIndexedIDs, err := scanStringColumn(ctx, tx, topicSQL.String(), topicArgs...)
	if err != nil {
		return nil, err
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
