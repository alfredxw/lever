package store

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
	"github.com/google/uuid"
	"lever/internal/model"
	"lever/internal/secretstore"
	"lever/internal/sqlitedb"
)

type Store struct {
	LiveText   LiveText
	DeviceID   string
	EpochID    string
	DB         *sql.DB
	readDB     *sql.DB
	Dir        string
	Secrets    *secretstore.Store
	remotePriv ed25519.PrivateKey
	remotePub  ed25519.PublicKey
	lock       *flock.Flock
	publishMu  sync.Mutex
	mu         sync.Mutex
	watchers   map[chan struct{}]struct{}
}

const taskSourceSyncKindColumn = "sync_kind TEXT NOT NULL DEFAULT 'both' CHECK(sync_kind IN ('issue','pr','both'))"

// StarterAgentPending is recorded before the agents table is first created.
const StarterAgentPending = "starter_agent_pending"

// PermissionSetupPending is recorded before the agents table is first created
// so a fresh installation can prompt the user to choose Auto or YOLO defaults.
const PermissionSetupPending = "permission_setup_pending"

// DesktopRestartSuspended marks that active executions were cleanly suspended
// for a desktop restart so queued turns do not block relaunch or auto-pause.
const DesktopRestartSuspended = "desktop_restart_suspended"

var ErrInUse = errors.New("data directory is already in use")

// OpenConnection opens the WAL database without taking the backend's instance
// lock or running migrations.
func OpenConnection(dir string) (*sql.DB, error) {
	return sqlitedb.OpenWriter(filepath.Join(dir, "lever.db"), sqlitedb.OpenOptions{})
}

func Open(dir string) (*Store, error) {
	return OpenWithOptions(dir, OpenOptions{})
}

func OpenWithOptions(dir string, opts OpenOptions) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	_ = secretstore.HardenDir(dir)
	lock := flock.New(filepath.Join(dir, "lever.lock"))
	locked, err := lock.TryLock()
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, ErrInUse
	}
	secrets, err := secretstore.Open(dir)
	if err != nil {
		_ = lock.Unlock()
		return nil, err
	}
	dbPath := filepath.Join(dir, "lever.db")
	db, err := sqlitedb.OpenWriter(dbPath, sqlitedb.OpenOptions{})
	if err != nil {
		secrets.Close()
		_ = lock.Unlock()
		return nil, err
	}
	s := &Store{DB: db, Dir: dir, Secrets: secrets, lock: lock, watchers: make(map[chan struct{}]struct{})}
	ctx := context.Background()
	if err = sqlitedb.Migrate(ctx, db, storeMigrateOptions(dbPath, opts.OnMigrationProgress)); err == nil {
		_, err = db.ExecContext(ctx, perfIndexesDDL)
	}
	if err == nil {
		err = s.loadRemoteIdentity(ctx)
	}
	if err == nil {
		err = s.initEpoch()
	}
	if err == nil {
		s.readDB, err = sqlitedb.OpenReader(dbPath, sqlitedb.OpenOptions{ReadMaxOpen: 8})
	}
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func addStoreColumns(tx *sql.Tx) error {
	for _, column := range []struct{ table, name, definition string }{
		{"note_handovers", "one_click", "INTEGER NOT NULL DEFAULT 0"},
		{"automations", "bound_chat_id", "TEXT REFERENCES chats(id)"},
		{"automations", "bound_chats", "TEXT NOT NULL DEFAULT '{}'"},
		{"automations", "bound_session_id", "TEXT"},
		{"automations", "bound_sessions", "TEXT NOT NULL DEFAULT '{}'"},
		{"automation_runs", "work_item", "INTEGER NOT NULL DEFAULT 1"},
		{"automation_runs", "target_id", "TEXT NOT NULL DEFAULT ''"},
		{"automation_runs", "agent_id", "TEXT NOT NULL DEFAULT ''"},
		{"automation_runs", "event_payload", "TEXT NOT NULL DEFAULT ''"},
		{"automation_runs", "snoozed_until", "INTEGER NOT NULL DEFAULT 0"},
		{"task_triage", "disposition", "TEXT NOT NULL DEFAULT '' CHECK (disposition IN ('','todo','deleted'))"},
		{"task_triage", "snoozed_until", "INTEGER NOT NULL DEFAULT 0"},
		{"chats", "title_run_id", "TEXT"},
		{"sessions", "title_run_id", "TEXT"},
		{"task_sources", "lark_section_ids", "TEXT NOT NULL DEFAULT '[]'"},
		{"task_sources", "lark_excluded_task_ids", "TEXT NOT NULL DEFAULT '[]'"},
		{"task_sources", "lark_filters", "TEXT NOT NULL DEFAULT 'null'"},
		{"task_sources", "config_json", "TEXT NOT NULL DEFAULT 'null'"},
		{"task_sources", "summary", "TEXT NOT NULL DEFAULT ''"},
		{"task_sources", "intake_mode", "TEXT NOT NULL DEFAULT 'triage' CHECK (intake_mode IN ('triage','todo','auto_assign'))"},
		{"task_sources", "default_agent_id", "TEXT REFERENCES agents(id) ON DELETE SET NULL"},
		{"task_sources", "auto_queue", "INTEGER NOT NULL DEFAULT 0"},
		{"task_sources", "safe_plan_only", "INTEGER NOT NULL DEFAULT 1"},
		{"issues", "note_task_id", "TEXT NOT NULL DEFAULT ''"},
		{"issues", "accepted", "INTEGER NOT NULL DEFAULT 0"},
		{"issues", "deleted", "INTEGER NOT NULL DEFAULT 0"},
		{"issues", "delete_reason", "TEXT NOT NULL DEFAULT ''"},
		{"external_tasks", "in_scope", "INTEGER NOT NULL DEFAULT 1"},
		{"personal_channel_turns", "reaction", "TEXT NOT NULL DEFAULT ''"},
		{"personal_channel_turns", "reaction_status", "TEXT NOT NULL DEFAULT ''"},
		{"personal_channel_turns", "chat_name", "TEXT NOT NULL DEFAULT ''"},
		{"personal_channel_turns", "reply_mode", "TEXT NOT NULL DEFAULT ''"},
		{"channel_deliveries", "attempts", "INTEGER NOT NULL DEFAULT 0"},
		{"channel_deliveries", "next_retry_at", "INTEGER NOT NULL DEFAULT 0"},
		{"channel_deliveries", "context_ready", "INTEGER NOT NULL DEFAULT 1"},
		{"provider_catalogs", "updated_at", "INTEGER NOT NULL DEFAULT 0"},
	} {
		var hasTable bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=?)", column.table).Scan(&hasTable); err != nil {
			return err
		}
		if !hasTable {
			continue
		}
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name=?)", column.table, column.name).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err := tx.Exec("ALTER TABLE " + column.table + " ADD COLUMN " + column.name + " " + column.definition); err != nil {
				return err
			}
		}
	}
	return nil
}

// ReadDB returns the concurrent WAL reader pool when available, or falls back
// to DB in tests that construct Store directly.
func (s *Store) ReadDB() *sql.DB {
	if s.readDB != nil {
		return s.readDB
	}
	return s.DB
}

func (s *Store) initEpoch() error {
	var ep string
	err := s.DB.QueryRow("SELECT value FROM settings WHERE key='db_epoch'").Scan(&ep)
	if errors.Is(err, sql.ErrNoRows) || ep == "" {
		ep = uuid.NewString()
		if _, err := s.DB.Exec("INSERT OR REPLACE INTO settings(key,value) VALUES('db_epoch',?)", ep); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	s.EpochID = ep
	return nil
}

// Epoch returns the durable database epoch UUID. It changes whenever a database
// is freshly initialized or restored from another host/backup.
func (s *Store) Epoch() string {
	return s.EpochID
}

// CurrentCursorTx reads the authoritative (epoch, sequence) cursor inside the
// caller's read transaction so snapshots and event watermarks are atomic.
func (s *Store) CurrentCursorTx(ctx context.Context, q Queryer) (model.SyncCursor, error) {
	var seq int64
	if err := q.QueryRowContext(ctx, "SELECT COALESCE(MAX(sequence),0) FROM events").Scan(&seq); err != nil {
		return model.SyncCursor{}, err
	}
	return model.SyncCursor{Epoch: s.EpochID, Sequence: seq}, nil
}

func (s *Store) Close() error {
	var readErr error
	if s.readDB != nil {
		readErr = s.readDB.Close()
	}
	sqlitedb.Optimize(s.DB)
	clear(s.remotePriv)
	s.remotePriv = nil
	if s.Secrets != nil {
		s.Secrets.Close()
	}
	return errors.Join(readErr, s.DB.Close(), s.lock.Unlock())
}

func JSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

type Queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func Get[T any](ctx context.Context, q Queryer, query string, args ...any) (T, error) {
	var value T
	var raw string
	if err := q.QueryRowContext(ctx, query, args...).Scan(&raw); err != nil {
		return value, err
	}
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return value, err
	}
	return value, nil
}

func List[T any](ctx context.Context, q Queryer, query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []T{}
	for rows.Next() {
		var raw string
		var value T
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

func (s *Store) Write(ctx context.Context, fn func(*sql.Tx) error) error {
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.mu.Lock()
	for ch := range s.watchers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
	return nil
}

func Event(tx *sql.Tx, event model.Event) error {
	// Keep replay cursors and references, not thousands of copies of growing
	// transcripts. Events are invalidations; replay hydrates current projections.
	if event.Run != nil {
		event.RunID = event.Run.ID
		if event.SessionID == "" {
			event.SessionID = event.Run.SessionID
		}
		event.Run = nil
	}
	if event.Request != nil {
		event.RequestID = event.Request.ID
		if event.SessionID == "" {
			event.SessionID = event.Request.SessionID
		}
		event.Request = nil
	}
	if event.Runtime != nil {
		event.Runtime = nil
	}
	res, err := tx.Exec("INSERT INTO events(data) VALUES (?)", JSON(event))
	if err != nil {
		return err
	}
	id, idErr := res.LastInsertId()
	if idErr == nil {
		if err := recordSyncChangeTx(tx, id, event); err != nil {
			return err
		}
		if id%100 == 0 {
			_, err = tx.Exec("DELETE FROM events WHERE sequence < ?", id-2000)
		}
	}
	return err
}

func SaveRun(tx *sql.Tx, run model.Run) error {
	return SaveRunSnapshot(tx, &run)
}

func SaveRunSnapshot(tx *sql.Tx, snapshot *model.Run) error {
	run := *snapshot
	previous, err := Get[model.Run](context.Background(), tx, "SELECT data FROM runs WHERE id=?", run.ID)
	if err != nil {
		return err
	}
	if previous.UnreadSequence >= run.UnreadSequence {
		run.UnreadSequence = previous.UnreadSequence
		run.PreviousUnreadSequence = previous.PreviousUnreadSequence
	}
	if len(previous.Notifications) > 0 && len(run.Notifications) > 0 {
		actedByID := make(map[string]*model.NotificationActionReceipt, len(previous.Notifications))
		for _, prev := range previous.Notifications {
			if prev.ID != "" && prev.Acted != nil {
				copied := *prev.Acted
				actedByID[prev.ID] = &copied
			}
		}
		if len(actedByID) > 0 {
			merged := append([]model.ScriptNotification(nil), run.Notifications...)
			changed := false
			for i := range merged {
				if merged[i].Acted == nil {
					if acted, ok := actedByID[merged[i].ID]; ok {
						merged[i].Acted = acted
						changed = true
					}
				}
			}
			if changed {
				run.Notifications = merged
			}
		}
	}
	run.Channel, run.WaitingOn, run.ScopePaths = nil, nil, nil
	stored := run
	if err := offloadRunToolOutputs(tx, &stored); err != nil {
		return err
	}
	if err := removeReplacedToolOutputs(tx, &previous, &stored); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE runs SET status=?,data=? WHERE id=?", stored.Status, JSON(stored), stored.ID); err != nil {
		return err
	}
	if err := syncRunMessages(tx, previous, run); err != nil {
		return err
	}
	if err := Event(tx, model.Event{Type: "run", ChatID: run.ChatID, Run: &run}); err != nil {
		return err
	}
	if previous.Sequence == 0 || previous.Status != run.Status || !slices.Equal(previous.AfterRunIDs, run.AfterRunIDs) {
		if err := notifyDelegation(tx, run.ID); err != nil {
			return err
		}
		if err := notifyDependentRuns(tx, run.ID); err != nil {
			return err
		}
	}
	if err := updateActivity(tx, previous, run); err != nil {
		return err
	}
	snapshot.Items = stored.Items
	return nil
}

func notifyDependentRuns(tx *sql.Tx, afterRunID string) error {
	rows, err := tx.Query(`WITH RECURSIVE downstream(id, chat_id) AS (
  SELECT r.id, r.chat_id FROM run_dependencies d
  JOIN runs r ON r.id=d.run_id
  WHERE d.after_run_id=? AND r.status='queued'
  UNION
  SELECT r.id, r.chat_id FROM run_dependencies d
  JOIN runs r ON r.id=d.run_id
  JOIN downstream ds ON d.after_run_id=ds.id
  WHERE r.status='queued'
) SELECT id, chat_id FROM downstream`, afterRunID)
	if err != nil {
		return err
	}
	type dep struct{ id, chatID string }
	var deps []dep
	for rows.Next() {
		var item dep
		if err := rows.Scan(&item.id, &item.chatID); err != nil {
			rows.Close()
			return err
		}
		deps = append(deps, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, item := range deps {
		if err := Event(tx, model.Event{Type: "run", ChatID: item.chatID, RunID: item.id}); err != nil {
			return err
		}
	}
	return nil
}

func InsertRun(tx *sql.Tx, run *model.Run, commandID, hash string) error {
	if run.CommandID == "" && commandID != "" {
		run.CommandID = commandID
	}
	initial := *run
	initial.Sequence = 0
	r, err := tx.Exec("INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES(?,?,?,?,?,?,?,?)", run.ID, run.SessionID, run.ChatID, run.AgentID, commandID, hash, run.Status, JSON(initial))
	if err != nil {
		return err
	}
	if run.Sequence == 0 {
		run.Sequence, err = r.LastInsertId()
		if err != nil {
			return err
		}
	}
	return SaveRun(tx, *run)
}

// SupersedeRuns removes turns from the active conversation while preserving their outcomes.
func SupersedeRuns(tx *sql.Tx, from model.Run, session *model.Session) error {
	if err := deleteSupersededRunMessages(tx, from); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE runs SET data=json_set(data,'$.superseded',json('true'))
WHERE session_id=? AND position>=? AND status IN ('completed','failed','interrupted','paused')`, from.SessionID, from.Sequence); err != nil {
		return err
	}
	// Replacing the message that named a Topic also replaces its generated name.
	cleared, err := tx.Exec(`UPDATE sessions SET title_run_id=NULL,data=json_remove(data,'$.title')
WHERE id=? AND title_run_id=?`, session.ID, from.ID)
	if err != nil {
		return err
	}
	if n, err := cleared.RowsAffected(); err != nil {
		return err
	} else if n > 0 {
		session.Title = ""
	}
	if _, err := tx.Exec(`UPDATE sessions SET activity=json_set(activity,'$.title',COALESCE(json_extract(data,'$.title'),'')) WHERE id=? AND NOT EXISTS (
  SELECT 1 FROM runs WHERE session_id=? AND position<? AND status IN ('completed','failed','interrupted','paused')
)`, from.SessionID, from.SessionID, from.Sequence); err != nil {
		return err
	}
	return Event(tx, model.Event{Type: "run", ChatID: from.ChatID, RunID: from.ID})
}

func SaveRequest(tx *sql.Tx, request model.Request) error {
	var prevStatus string
	if err := tx.QueryRow("SELECT status FROM requests WHERE id=?", request.ID).Scan(&prevStatus); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err := tx.Exec("INSERT INTO requests(id,run_id,chat_id,status,data) VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET status=excluded.status,data=excluded.data", request.ID, request.RunID, request.ChatID, request.Status, JSON(request))
	if err != nil {
		return err
	}
	if err := Event(tx, model.Event{Type: "request", ChatID: request.ChatID, Request: &request}); err != nil {
		return err
	}
	if prevStatus == "pending" {
		return nil
	}
	return requestActivity(tx, request)
}

func (s *Store) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.watchers[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() { s.mu.Lock(); delete(s.watchers, ch); s.mu.Unlock() }
}

// Events keeps the last cursor in each group of consecutive updates to the same
// run. The second result reports whether the original page was full.
func (s *Store) Events(ctx context.Context, after int64) ([]model.Event, bool, error) {
	page, err := s.ReplayPage(ctx, after)
	if err == nil {
		page.Events, err = s.HydrateEvents(ctx, page.Events, false)
	}
	return page.Events, page.Full, err
}

type ReplayPage struct {
	Events []model.Event
	Cursor int64
	Full   bool
	Reset  bool
}

func (s *Store) LatestEventSequence(ctx context.Context) (int64, error) {
	var last int64
	err := s.ReadDB().QueryRowContext(ctx, "SELECT coalesce(max(sequence),0) FROM events").Scan(&last)
	return last, err
}

func (s *Store) ReplayPage(ctx context.Context, after int64) (ReplayPage, error) {
	return s.ReplayPageWithEpoch(ctx, "", after)
}

func (s *Store) ReplayPageWithEpoch(ctx context.Context, epoch string, after int64) (ReplayPage, error) {
	const pageSize = 100
	page := ReplayPage{Cursor: after}
	tx, err := s.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	var first, last int64
	if err := tx.QueryRowContext(ctx, "SELECT coalesce((SELECT min(sequence) FROM events),0), coalesce((SELECT max(sequence) FROM events),0)").Scan(&first, &last); err != nil {
		return page, err
	}
	if (epoch != "" && s.EpochID != "" && epoch != s.EpochID) || after < first-1 || after > last {
		page.Reset, page.Cursor = true, last
		return page, nil
	}
	rows, err := tx.QueryContext(ctx, "SELECT sequence,data FROM events WHERE sequence>? ORDER BY sequence LIMIT ?", after, pageSize)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	scanned := 0
	var lastRunIdx map[[2]string]int
	var lastRuntimeIdx map[[2]string]int
	dropped := 0
	for rows.Next() {
		scanned++
		var e model.Event
		var raw string
		var seq int64
		if err := rows.Scan(&seq, &raw); err != nil {
			return page, err
		}
		if err := json.Unmarshal([]byte(raw), &e); err != nil {
			return page, err
		}
		e.Sequence = seq
		e.Epoch = s.EpochID
		page.Cursor = seq
		if e.Type == "run" && e.RunID != "" {
			key := [2]string{e.ChatID, e.RunID}
			if lastRunIdx == nil {
				lastRunIdx = make(map[[2]string]int)
			}
			if prevIdx, ok := lastRunIdx[key]; ok {
				page.Events[prevIdx].Sequence = 0
				dropped++
			}
			lastRunIdx[key] = len(page.Events)
		} else if e.Type == "session-runtime" && e.SessionID != "" {
			key := [2]string{e.ChatID, e.SessionID}
			if lastRuntimeIdx == nil {
				lastRuntimeIdx = make(map[[2]string]int)
			}
			if prevIdx, ok := lastRuntimeIdx[key]; ok {
				page.Events[prevIdx].Sequence = 0
				dropped++
			}
			lastRuntimeIdx[key] = len(page.Events)
		}
		page.Events = append(page.Events, e)
	}
	if dropped > 0 {
		compacted := page.Events[:0]
		for _, e := range page.Events {
			if e.Sequence != 0 {
				compacted = append(compacted, e)
			}
		}
		page.Events = compacted
	}
	page.Full = scanned == pageSize
	return page, rows.Err()
}

func (s *Store) HydrateEvents(ctx context.Context, events []model.Event, lazyToolOutputs bool) ([]model.Event, error) {
	if len(events) == 0 {
		return events, nil
	}
	tx, err := s.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	type hydratedRuntime struct {
		agentID string
		runtime model.SessionRuntime
		missing bool
	}
	runIDSet := make(map[string]struct{})
	reqIDSet := make(map[string]struct{})
	convIDSet := make(map[string]struct{})
	for _, e := range events {
		if e.RunID != "" {
			runIDSet[e.RunID] = struct{}{}
		}
		if e.RequestID != "" {
			reqIDSet[e.RequestID] = struct{}{}
		}
		if e.SessionID != "" && (e.Type == "session-evidences" || e.Type == "session-pr" || e.Type == "script-notification") {
			convIDSet[e.SessionID] = struct{}{}
		}
	}

	runs := make(map[string]*model.Run, len(runIDSet))
	if len(runIDSet) > 0 {
		ids := make([]string, 0, len(runIDSet))
		for id := range runIDSet {
			ids = append(ids, id)
		}
		rows, err := tx.QueryContext(ctx,
			`SELECT r.id, `+RunWithOverviewFields+` FROM runs r
LEFT JOIN channel_deliveries d ON d.run_id=r.id AND d.part='answer'
WHERE r.id IN (SELECT value FROM json_each(?))`, JSON(ids))
		if err != nil {
			return nil, err
		}
		var offloaded []*model.Run
		for rows.Next() {
			var id, raw string
			if err := rows.Scan(&id, &raw); err != nil {
				rows.Close()
				return nil, err
			}
			var v model.Run
			if err := json.Unmarshal([]byte(raw), &v); err != nil {
				rows.Close()
				return nil, err
			}
			runs[id] = &v
			if v.SessionID != "" {
				convIDSet[v.SessionID] = struct{}{}
			}
			if !lazyToolOutputs && hasOffloadedToolItems(&v) {
				offloaded = append(offloaded, &v)
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
		if len(offloaded) > 0 {
			if err := HydrateRunToolOutputs(ctx, tx, offloaded...); err != nil {
				return nil, err
			}
		}
	}

	requests := make(map[string]*model.Request, len(reqIDSet))
	if len(reqIDSet) > 0 {
		ids := make([]string, 0, len(reqIDSet))
		for id := range reqIDSet {
			ids = append(ids, id)
		}
		rows, err := tx.QueryContext(ctx,
			"SELECT id, data FROM requests WHERE id IN (SELECT value FROM json_each(?))", JSON(ids))
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, raw string
			if err := rows.Scan(&id, &raw); err != nil {
				rows.Close()
				return nil, err
			}
			var v model.Request
			if err := json.Unmarshal([]byte(raw), &v); err != nil {
				rows.Close()
				return nil, err
			}
			requests[id] = &v
			if v.SessionID != "" {
				convIDSet[v.SessionID] = struct{}{}
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}

	conversations := make(map[string]*model.Conversation, len(convIDSet))
	if len(convIDSet) > 0 {
		ids := make([]string, 0, len(convIDSet))
		for id := range convIDSet {
			ids = append(ids, id)
		}
		rows, err := tx.QueryContext(ctx,
			`SELECT s.id, `+strings.TrimPrefix(ConversationQuery, "SELECT ")+` WHERE s.id IN (SELECT value FROM json_each(?))`,
			JSON(ids))
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, raw string
			if err := rows.Scan(&id, &raw); err != nil {
				rows.Close()
				return nil, err
			}
			var v model.Conversation
			if err := json.Unmarshal([]byte(raw), &v); err != nil {
				rows.Close()
				return nil, err
			}
			conversations[id] = &v
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}

	runtimes := map[string]*hydratedRuntime{}
	out := make([]model.Event, 0, len(events))
	for _, e := range events {
		var sessionID string
		if e.RunID != "" {
			v := runs[e.RunID]
			if v == nil {
				continue
			}
			e.Run = v
			sessionID = v.SessionID
		}
		if e.RequestID != "" {
			v := requests[e.RequestID]
			if v == nil {
				continue
			}
			e.Request = v
			sessionID = v.SessionID
		}
		if e.Type == "session-runtime" && e.SessionID != "" {
			hr := runtimes[e.SessionID]
			if hr == nil {
				hr = &hydratedRuntime{}
				var rawRuntime, agentID string
				err := tx.QueryRowContext(ctx,
					`SELECT coalesce(json_extract(s.data,'$.runtime'),''),
						coalesce(nullif(json_extract(s.data,'$.agentId'),''), c.agent_id, '')
					FROM sessions s LEFT JOIN chats c ON c.id=s.chat_id WHERE s.id=?`,
					e.SessionID,
				).Scan(&rawRuntime, &agentID)
				if errors.Is(err, sql.ErrNoRows) {
					hr.missing = true
				} else if err != nil {
					return nil, err
				} else {
					hr.agentID = agentID
					if rawRuntime != "" && rawRuntime != "null" {
						if err := json.Unmarshal([]byte(rawRuntime), &hr.runtime); err != nil {
							return nil, err
						}
					}
					// Strip internal backend-only fields before wire broadcast.
					hr.runtime.PromptedAt = ""
					hr.runtime.MemoryInjected = false
				}
				runtimes[e.SessionID] = hr
			}
			if hr.missing {
				continue
			}
			if e.AgentID == "" && hr.agentID != "" {
				e.AgentID = hr.agentID
			}
			rtCopy := hr.runtime
			e.Runtime = &rtCopy
		}
		if sessionID == "" && e.SessionID != "" && (e.Type == "session-evidences" || e.Type == "session-pr" || e.Type == "script-notification") {
			sessionID = e.SessionID
		}
		if e.SessionID == "" && sessionID != "" {
			e.SessionID = sessionID
		}
		if sessionID != "" {
			if conv := conversations[sessionID]; conv != nil && conv.ID != "" {
				e.Conversation = conv
			}
		}
		out = append(out, e)
	}
	return out, nil
}

type RestartRun struct {
	ID       string `json:"id"`
	Continue bool   `json:"continue"`
}

type DesktopRestartBlocker struct {
	RunID     string `json:"runId"`
	AgentName string `json:"agentName,omitempty"`
	Status    string `json:"status"`
	StartedAt string `json:"startedAt,omitempty"`
	Input     string `json:"input,omitempty"`
}

// DesktopRestartBlockers lists active or ready queued runs that still depend
// on the current backend process.
func DesktopRestartBlockers(dir string) ([]DesktopRestartBlocker, error) {
	if _, err := os.Stat(filepath.Join(dir, "lever.db")); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	db, err := sqlitedb.OpenReader(filepath.Join(dir, "lever.db"), sqlitedb.OpenOptions{ReadMaxOpen: 1})
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var hasRuns bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='runs')`).Scan(&hasRuns); err != nil || !hasRuns {
		return nil, err
	}
	var suspended bool
	_ = db.QueryRow(`SELECT EXISTS(SELECT 1 FROM settings WHERE key=? AND value='1')`, DesktopRestartSuspended).Scan(&suspended)
	query := `SELECT r.id, COALESCE(json_extract(a.data,'$.name'), r.agent_id), r.status,
		COALESCE(json_extract(r.data,'$.startedAt'), json_extract(r.data,'$.createdAt'), ''),
		COALESCE(json_extract(r.data,'$.input'), '')
		FROM runs r
		LEFT JOIN agents a ON a.id=r.agent_id
		JOIN sessions s ON s.id=r.session_id
		WHERE r.status IN ('starting','running','waiting_user','cancelling','steering')`
	if !suspended {
		query += `
		   OR (r.status='queued'
		       AND json_extract(s.data,'$.queuePaused') IS NOT 1
		       AND NOT EXISTS (SELECT 1 FROM runs prev WHERE prev.session_id=r.session_id AND prev.sequence<r.sequence AND prev.status IN ('paused','unknown'))
		       AND NOT EXISTS (SELECT 1 FROM run_dependencies rd JOIN runs dep ON dep.id=rd.after_run_id WHERE rd.run_id=r.id AND dep.status<>'completed'))`
	}
	query += ` ORDER BY r.sequence`
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var blockers []DesktopRestartBlocker
	for rows.Next() {
		var b DesktopRestartBlocker
		if err := rows.Scan(&b.RunID, &b.AgentName, &b.Status, &b.StartedAt, &b.Input); err != nil {
			return nil, err
		}
		blockers = append(blockers, b)
	}
	return blockers, rows.Err()
}

// DesktopRestartBusy reports whether active or ready queued runs still depend
// on the current backend process.
func DesktopRestartBusy(dir string) (bool, error) {
	blockers, err := DesktopRestartBlockers(dir)
	return len(blockers) > 0, err
}

const restartUnconfirmed = "The backend stopped before the runtime confirmed a result. Verify that the previous execution has stopped before continuing."

func (s *Store) Recover(ctx context.Context) ([]RestartRun, error) {
	var restarts []RestartRun
	err := s.Write(ctx, func(tx *sql.Tx) error {
		var suspended bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM settings WHERE key=? AND value='1')`, DesktopRestartSuspended).Scan(&suspended); err != nil {
			return err
		}
		if suspended {
			if _, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE key=?`, DesktopRestartSuspended); err != nil {
				return err
			}
		}
		// Read stop and approval evidence before expiring requests or pausing queues.
		var err error
		restarts, err = List[RestartRun](ctx, tx, `SELECT json_object('id',r.id,'continue',json(CASE
			WHEN (json_extract(r.data,'$.resumeAfterShutdown')=1 OR (
				r.status IN ('starting','running') AND (json_extract(r.data,'$.nativeTurnId') IS NOT NULL OR
				json_extract(s.data,'$.queuePaused') IS NOT 1)))
			AND COALESCE(json_extract(r.data,'$.pauseRequested'),0)=0
			AND NOT EXISTS (SELECT 1 FROM requests WHERE run_id=r.id AND status='pending')
			THEN 'true' ELSE 'false' END))
			FROM runs r JOIN sessions s ON s.id=r.session_id
			JOIN providers p ON p.id=json_extract(r.data,'$.selection.provider')
			WHERE json_extract(p.data,'$.type') IN ('codex','claude') AND COALESCE(json_extract(s.data,'$.nativeId'),'')<>''
			AND (r.status IN ('starting','running','waiting_user','cancelling') OR
				((r.status='unknown' OR (r.status='interrupted' AND json_extract(r.data,'$.nativeTurnId') IS NOT NULL)) AND json_extract(r.data,'$.resumeAfterShutdown')=1) OR
				(r.status='unknown' AND json_extract(r.data,'$.error')=?))
			AND NOT EXISTS (SELECT 1 FROM runs next WHERE next.session_id=r.session_id AND next.sequence>r.sequence
				AND next.status NOT IN ('queued','steering','steered','cancelled'))`, restartUnconfirmed)
		if err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE channel_deliveries SET status='unknown' WHERE status='sending'"); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE channel_deliveries SET context_ready=1 WHERE context_ready=0"); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE personal_channel_turns SET context_ready=1 WHERE context_ready=0"); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE feishu_delivery_meta SET data=json_set(data,'$.contextPending',json('false')) WHERE coalesce(json_extract(data,'$.contextPending'),0)=1"); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE bot_channel_delivery_meta SET data=json_set(data,'$.contextPending',json('false')) WHERE coalesce(json_extract(data,'$.contextPending'),0)=1"); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM channel_inbound_dedup WHERE expires_at<=?", time.Now().UnixMilli()); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE personal_channel_turns SET reaction_status='unknown' WHERE reaction_status='pending'"); err != nil {
			return err
		}
		// Unfinished queues need an explicit resume after an unexpected stop, except
		// when runs were intentionally suspended for desktop restart or a session only
		// has queued work behind a paused/suspended run or paused/queued dependencies.
		if suspended {
			if _, err := tx.Exec(`UPDATE sessions SET data=json_set(data,'$.queuePaused',json('true'))
WHERE id IN (SELECT session_id FROM runs WHERE status IN ('steering','starting','running','waiting_user','cancelling'))
AND NOT EXISTS (SELECT 1 FROM chats c WHERE c.id=sessions.chat_id AND coalesce(json_extract(c.data,'$.source'),'')='channel')`); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec(`UPDATE sessions SET data=json_set(data,'$.queuePaused',json('true'))
WHERE id IN (SELECT session_id FROM runs WHERE status IN ('queued','steering','starting','running','waiting_user','cancelling'))
AND NOT EXISTS (SELECT 1 FROM chats c WHERE c.id=sessions.chat_id AND coalesce(json_extract(c.data,'$.source'),'')='channel')
AND NOT (
  NOT EXISTS (SELECT 1 FROM runs r WHERE r.session_id=sessions.id AND r.status IN ('steering','starting','running','waiting_user','cancelling','unknown'))
  AND (
    EXISTS (SELECT 1 FROM runs p WHERE p.session_id=sessions.id AND (p.status='paused' OR coalesce(json_extract(p.data,'$.resumeAfterShutdown'),0)=1))
    OR EXISTS (
      SELECT 1 FROM runs q
      WHERE q.id=(SELECT id FROM runs WHERE session_id=sessions.id AND status='queued' ORDER BY sequence LIMIT 1)
      AND EXISTS (SELECT 1 FROM run_dependencies rd JOIN runs dep ON dep.id=rd.after_run_id WHERE rd.run_id=q.id AND (dep.status IN ('paused','queued') OR coalesce(json_extract(dep.data,'$.resumeAfterShutdown'),0)=1))
      AND NOT EXISTS (SELECT 1 FROM run_dependencies rd JOIN runs dep ON dep.id=rd.after_run_id WHERE rd.run_id=q.id AND dep.status NOT IN ('completed','paused','queued') AND coalesce(json_extract(dep.data,'$.resumeAfterShutdown'),0)=0)
    )
  )
)`); err != nil {
				return err
			}
		}
		steers, err := List[model.Run](ctx, tx, `SELECT data FROM runs WHERE status='steering' OR (status='queued' AND json_extract(data,'$.steerRunId') IS NOT NULL)`)
		if err != nil {
			return err
		}
		for _, run := range steers {
			if run.Status == "queued" {
				run.SteerRunID, run.Delivery = "", "queue"
			} else {
				run.Status = "steered"
				run.Error = "Delivery was not confirmed before the backend stopped; this input will not be replayed."
			}
			if err := SaveRun(tx, run); err != nil {
				return err
			}
		}
		runs, err := List[model.Run](ctx, tx, "SELECT data FROM runs WHERE status IN ('starting','running','waiting_user','cancelling')")
		if err != nil {
			return err
		}
		for _, run := range runs {
			run.Status = "unknown"
			run.ModelQueuePosition = nil
			run.CanFinishWaiting = false
			run.CanSteer, run.SteerPending = false, false
			for i := range run.Items {
				if (run.Items[i].Kind == "user" || run.Items[i].Kind == "subagent") && run.Items[i].Status == "running" {
					run.Items[i].Status = "unknown"
				}
			}
			hadActiveBackground := false
			for i := range run.BackgroundTasks {
				if run.BackgroundTasks[i].Status == "running" || run.BackgroundTasks[i].Status == "quiet" {
					hadActiveBackground = true
					run.BackgroundTasks[i].Status = "interrupted"
				}
				run.BackgroundTasks[i].CanStop = false
			}
			if hadActiveBackground && run.BackgroundOutcome == "" {
				run.BackgroundOutcome = "interrupted"
			}
			run.Error = restartUnconfirmed
			if err := SaveRun(tx, run); err != nil {
				return err
			}
		}
		requests, err := List[model.Request](ctx, tx, "SELECT data FROM requests WHERE status='pending'")
		if err != nil {
			return err
		}
		for _, r := range requests {
			r.Status = "expired"
			if err := SaveRequest(tx, r); err != nil {
				return err
			}
		}
		return nil
	})
	return restarts, err
}

type PageOptions struct {
	ThroughID            string
	After                int64
	LazyToolOutputs      bool
	LazySteps            bool
	IncludeTopicPreviews bool
	IncludeMain          bool
	IncludeSession       bool
	PeerScope            *model.SharedScope
}

// unmarshalRun decodes a stored Run JSON blob. When lazySteps is true and the
// run is a completed multi-step turn eligible for DeferCompletedSteps, it skips
// full unmarshaling of discarded intermediate tool/reasoning items.
func unmarshalRun(raw string, lazySteps bool) (model.Run, error) {
	if !lazySteps {
		var run model.Run
		err := json.Unmarshal([]byte(raw), &run)
		return run, err
	}
	var envelope struct {
		model.Run
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
		return model.Run{}, err
	}
	run := envelope.Run
	rawItems := envelope.Items
	if len(rawItems) == 0 {
		if rawItems != nil {
			run.Items = []model.Item{}
		}
		return run, nil
	}
	decodeAll := func() (model.Run, error) {
		items := make([]model.Item, len(rawItems))
		for i, itemRaw := range rawItems {
			if err := json.Unmarshal(itemRaw, &items[i]); err != nil {
				return model.Run{}, err
			}
		}
		run.Items = items
		return run, nil
	}
	if run.Status != "completed" || len(rawItems) < 2 {
		return decodeAll()
	}
	kinds := make([]string, len(rawItems))
	emptyText := make([]bool, len(rawItems))
	retainedText := make([]bool, len(rawItems))
	lastOrdinary := -1
	activitySteps := 0
	for i, itemRaw := range rawItems {
		var probe struct {
			Kind       string            `json:"kind"`
			Phase      model.ItemPhase   `json:"phase"`
			Text       string            `json:"text"`
			Citations  []json.RawMessage `json:"citations"`
			ImageFiles []json.RawMessage `json:"imageFiles"`
		}
		if err := json.Unmarshal(itemRaw, &probe); err != nil {
			return model.Run{}, err
		}
		kind := probe.Kind
		kinds[i] = kind
		if kind == "user" || kind == "question" {
			return decodeAll()
		}
		if kind == "subagent" {
			continue
		}
		if kind == "text" || kind == "reasoning" {
			if kind == "text" && len(probe.Citations) == 0 && strings.ContainsRune(probe.Text, '\ue200') {
				return decodeAll()
			}
			if strings.TrimSpace(probe.Text) == "" {
				emptyText[i] = true
				continue
			}
			if kind == "text" && (run.Continued || !model.IsCollapsibleCompletedNarration(probe.Phase, probe.Text, len(probe.Citations) > 0, len(probe.ImageFiles) > 0)) {
				retainedText[i] = true
			}
		}
		lastOrdinary = i
		if kind != "text" {
			activitySteps++
		}
	}
	if lastOrdinary < 0 || kinds[lastOrdinary] != "text" || activitySteps == 0 {
		return decodeAll()
	}
	kept := make([]model.Item, 0, 2)
	omitted := 0
	for i, kind := range kinds {
		if kind == "subagent" {
			var item model.Item
			if err := json.Unmarshal(rawItems[i], &item); err != nil {
				return model.Run{}, err
			}
			kept = append(kept, item)
			continue
		}
		if emptyText[i] {
			continue
		}
		if i == lastOrdinary || retainedText[i] {
			var item model.Item
			if err := json.Unmarshal(rawItems[i], &item); err != nil {
				return model.Run{}, err
			}
			kept = append(kept, item)
		} else {
			omitted++
		}
	}
	if omitted == 0 {
		return decodeAll()
	}
	run.Items = kept
	run.StepCount = omitted
	return run, nil
}

func listRuns(ctx context.Context, q Queryer, lazySteps bool, query string, args ...any) ([]model.Run, error) {
	if !lazySteps {
		return List[model.Run](ctx, q, query, args...)
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Run, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		run, err := unmarshalRun(raw, true)
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

func (s *Store) SessionView(ctx context.Context, id string) (model.SessionView, error) {
	return s.SessionViewLazy(ctx, id, false, false)
}

func (s *Store) SessionViewLazy(ctx context.Context, id string, lazyToolOutputs, lazySteps bool) (model.SessionView, error) {
	tx, err := s.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return model.SessionView{}, err
	}
	defer tx.Rollback()
	v, err := s.SessionViewTx(ctx, tx, id, lazyToolOutputs, lazySteps)
	if err != nil {
		return v, err
	}
	return v, tx.Commit()
}

func (s *Store) SessionViewTx(ctx context.Context, tx *sql.Tx, id string, lazyToolOutputs, lazySteps bool) (model.SessionView, error) {
	var v model.SessionView
	var err error
	v.Session, err = Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", id)
	if err != nil {
		return v, err
	}
	if v.Session.Kind == "main" && strings.TrimSpace(v.Session.Title) == "" && v.Session.ChatID != "" {
		var chatTitle string
		if tErr := tx.QueryRowContext(ctx, "SELECT COALESCE(json_extract(data,'$.title'),'') FROM chats WHERE id=?", v.Session.ChatID).Scan(&chatTitle); tErr == nil && chatTitle != "" {
			v.Session.Title = chatTitle
		}
	}
	if v.Session.SourceRunID != "" {
		v.Source, err = ReadTopicSource(ctx, tx, v.Session)
		if err != nil {
			return v, err
		}
	}
	// Match the topic root in View, including a queued first message. A topic
	// with all its queued messages removed still has a usable reply composer.
	var rawRoot string
	err = tx.QueryRowContext(ctx, `SELECT `+RunWithWaitingOn+` FROM runs r
LEFT JOIN channel_deliveries d ON d.run_id=r.id AND d.part='answer'
WHERE r.session_id=? AND r.position IS NOT NULL AND r.status NOT IN ('steering','steered','cancelled') ORDER BY r.position LIMIT 1`, id).Scan(&rawRoot)
	if err == nil {
		root, err := unmarshalRun(rawRoot, lazySteps)
		if err != nil {
			return v, err
		}
		if !lazyToolOutputs {
			if err := HydrateRunToolOutputs(ctx, tx, &root); err != nil {
				return v, err
			}
		}
		v.Root = &root
	} else if !errors.Is(err, sql.ErrNoRows) {
		return v, err
	}
	return v, nil
}

func (s *Store) SessionRuns(ctx context.Context, id string, before int64) (model.SessionRuns, error) {
	return s.SessionRunPage(ctx, id, before, 40)
}

func (s *Store) ReadRun(ctx context.Context, id string, lazyToolOutputs bool) (model.Run, error) {
	tx, err := s.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return model.Run{}, err
	}
	defer tx.Rollback()
	run, err := Get[model.Run](ctx, tx, `SELECT `+RunWithWaitingOn+` FROM runs r
LEFT JOIN channel_deliveries d ON d.run_id=r.id AND d.part='answer' WHERE r.id=?`, id)
	if err != nil {
		return run, err
	}
	if !lazyToolOutputs {
		if err := HydrateRunToolOutputs(ctx, tx, &run); err != nil {
			return run, err
		}
	}
	s.LiveText.Overlay(&run)
	return run, tx.Commit()
}

func pageRequests(ctx context.Context, q Queryer, chatID, sessionID string, runs []model.Run) ([]model.Request, error) {
	ids := make([]string, 0, len(runs))
	for _, run := range runs {
		ids = append(ids, run.ID)
	}
	switch {
	case chatID != "" && sessionID == "":
		if len(ids) == 0 {
			return List[model.Request](ctx, q, `SELECT q.data FROM requests q
WHERE q.status='pending' AND q.chat_id=?1
ORDER BY q.rowid`, chatID)
		}
		return List[model.Request](ctx, q, `SELECT data FROM (
  SELECT q.rowid AS rid, q.data FROM requests q
  WHERE q.status='pending' AND q.chat_id=?1
  UNION
  SELECT q.rowid AS rid, q.data FROM requests q
  WHERE q.chat_id=?1 AND q.run_id IN (SELECT value FROM json_each(?2))
) ORDER BY rid`, chatID, JSON(ids))
	case sessionID != "" && chatID != "":
		if len(ids) == 0 {
			return List[model.Request](ctx, q, `SELECT q.data FROM requests q
CROSS JOIN runs r ON r.id=q.run_id
WHERE q.status='pending' AND q.chat_id=?1 AND r.session_id=?2
ORDER BY q.rowid`, chatID, sessionID)
		}
		return List[model.Request](ctx, q, `SELECT data FROM (
  SELECT q.rowid AS rid, q.data FROM requests q
  CROSS JOIN runs r ON r.id=q.run_id
  WHERE q.status='pending' AND q.chat_id=?1 AND r.session_id=?2
  UNION
  SELECT q.rowid AS rid, q.data FROM requests q
  WHERE q.run_id IN (SELECT value FROM json_each(?3))
) ORDER BY rid`, chatID, sessionID, JSON(ids))
	case sessionID != "" && chatID == "":
		if len(ids) == 0 {
			return List[model.Request](ctx, q, `SELECT q.data FROM requests q
CROSS JOIN runs r ON r.id=q.run_id
WHERE q.status='pending' AND r.session_id=?1
ORDER BY q.rowid`, sessionID)
		}
		return List[model.Request](ctx, q, `SELECT data FROM (
  SELECT q.rowid AS rid, q.data FROM requests q
  CROSS JOIN runs r ON r.id=q.run_id
  WHERE q.status='pending' AND r.session_id=?1
  UNION
  SELECT q.rowid AS rid, q.data FROM requests q
  WHERE q.run_id IN (SELECT value FROM json_each(?2))
) ORDER BY rid`, sessionID, JSON(ids))
	default:
		return List[model.Request](ctx, q, `SELECT q.data FROM requests q
JOIN runs r ON r.id=q.run_id
WHERE (?1='' OR q.chat_id=?1)
  AND (?2='' OR r.session_id=?2)
  AND (q.status='pending' OR q.run_id IN (SELECT value FROM json_each(?3)))
ORDER BY q.rowid`, chatID, sessionID, JSON(ids))
	}
}

func (s *Store) SessionRunPage(ctx context.Context, id string, before int64, limit int) (model.SessionRuns, error) {
	return s.SessionRunPageWithOptions(ctx, id, before, limit, PageOptions{})
}

func (s *Store) SessionRunPageWithOptions(ctx context.Context, id string, before int64, limit int, opts PageOptions) (model.SessionRuns, error) {
	tx, err := s.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return model.SessionRuns{}, err
	}
	defer tx.Rollback()
	v, err := s.SessionRunPageTx(ctx, tx, id, before, limit, opts)
	if err != nil {
		return v, err
	}
	return v, tx.Commit()
}

func (s *Store) SessionRunPageTx(ctx context.Context, tx *sql.Tx, id string, before int64, limit int, opts PageOptions) (model.SessionRuns, error) {
	var v model.SessionRuns
	var target int64
	if opts.ThroughID != "" {
		err := tx.QueryRowContext(ctx, `SELECT position FROM runs WHERE id=? AND session_id=? AND position IS NOT NULL
AND status NOT IN ('queued','steering','steered','cancelled')`, opts.ThroughID, id).Scan(&target)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return v, err
		}
	}
	window, err := readHistoryWindow(ctx, tx, "SELECT r.position FROM runs r"+sessionHistoryFilter, id, before, opts.After, target, limit)
	if err != nil {
		return v, err
	}
	v.NextBefore, v.NextAfter = window.nextBefore, window.nextAfter
	v.Runs, err = listRuns(ctx, tx, opts.LazySteps, `SELECT `+RunWithWaitingOn+` FROM runs r
LEFT JOIN channel_deliveries d ON d.run_id=r.id AND d.part='answer'`+sessionHistoryFilter+
		" ORDER BY r.position DESC", id, window.first, window.last)
	if err != nil {
		return v, err
	}
	if !opts.LazyToolOutputs {
		if err := HydrateRunsToolOutputs(ctx, tx, v.Runs); err != nil {
			return v, err
		}
	}
	s.LiveText.overlayRuns(v.Runs)
	chatID := ""
	if len(v.Runs) > 0 {
		chatID = v.Runs[0].ChatID
	} else {
		_ = tx.QueryRowContext(ctx, "SELECT chat_id FROM sessions WHERE id=?", id).Scan(&chatID)
	}
	v.Requests, err = pageRequests(ctx, tx, chatID, id, v.Runs)
	if err != nil {
		return v, err
	}
	if opts.IncludeSession {
		sv, svErr := s.SessionViewTx(ctx, tx, id, opts.LazyToolOutputs, opts.LazySteps)
		if svErr == nil {
			v.SessionView = &sv
		} else if !errors.Is(svErr, sql.ErrNoRows) {
			return v, svErr
		}
	}
	cursor, err := s.CurrentCursorTx(ctx, tx)
	if err != nil {
		return v, err
	}
	v.Cursor = cursor.Sequence
	v.SyncCursor = &cursor
	return v, nil
}

func (s *Store) ChatTopics(ctx context.Context, chatID string, limit int) ([]model.TopicSummary, error) {
	page, err := s.readChatTopics(ctx, chatID, 0, limit)
	return page.Topics, err
}

func (s *Store) ChatTopicsPage(ctx context.Context, chatID string, before int64, limit int) (model.ChatTopicsPage, error) {
	if limit < 1 || limit > 40 {
		limit = 40
	}
	return s.readChatTopics(ctx, chatID, before, limit)
}

func (s *Store) readChatTopics(ctx context.Context, chatID string, before int64, limit int) (model.ChatTopicsPage, error) {
	page := model.ChatTopicsPage{Topics: []model.TopicSummary{}}
	if before == 0 {
		before = math.MaxInt64
	}
	fetch := limit
	if limit > 0 {
		fetch++ // Look ahead one row to distinguish a full last page from a continuation.
	}
	rows, err := s.ReadDB().QueryContext(ctx, `
SELECT s.rowid, s.id, COALESCE(root.id,''), substr(COALESCE(
  NULLIF(json_extract(s.data,'$.title'),''),
  NULLIF(trim(json_extract(root.data,'$.input')),''),
  NULLIF(trim(json_extract(root.data,'$.quote.text')),''),
  json_extract(root.data,'$.attachments[0].name'),
  json_extract(root.data,'$.references[0].name'),''
),1,120), COALESCE((
  SELECT status FROM runs WHERE session_id=s.id AND position IS NOT NULL AND status NOT IN ('steering','steered','cancelled')
  ORDER BY position DESC LIMIT 1
),''), COALESCE(json_extract(s.data,'$.createdAt'),'')
FROM sessions s LEFT JOIN runs root ON root.id=(
  SELECT id FROM runs WHERE session_id=s.id AND position IS NOT NULL AND status NOT IN ('steering','steered','cancelled') ORDER BY position LIMIT 1
)
WHERE s.chat_id=? AND s.kind='topic' AND s.rowid<?
ORDER BY s.rowid DESC LIMIT ?`, chatID, before, fetch)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	var position int64
	for rows.Next() {
		if limit > 0 && len(page.Topics) == limit {
			page.NextBefore = position
			break
		}
		var topic model.TopicSummary
		if err := rows.Scan(&position, &topic.ID, &topic.RootRunID, &topic.Title, &topic.Status, &topic.CreatedAt); err != nil {
			return page, err
		}
		page.Topics = append(page.Topics, topic)
	}
	return page, rows.Err()
}

func (s *Store) View(ctx context.Context, chatID string, before int64) (model.ChatView, error) {
	return s.ChatPage(ctx, chatID, before, 40)
}

const RunWithChannelReceipt = `CASE WHEN d.run_id IS NULL THEN r.data ELSE json_set(r.data,'$.channel',json_object('status',d.status)) END`

const runWaitingOnExpr = `(SELECT json_group_array(json(dep_json)) FROM (
  SELECT json_object(
    'runId', dep.id,
    'sessionId', dep.session_id,
    'chatId', dep.chat_id,
    'agentId', dep.agent_id,
    'topic', json(CASE WHEN ds.kind='topic' THEN 'true' ELSE 'false' END),
    'title', substr(COALESCE(
      CASE WHEN ds.kind='topic' THEN NULLIF(json_extract(ds.data,'$.title'),'') ELSE NULLIF(json_extract(dc.data,'$.title'),'') END,
      NULLIF(trim(json_extract(dep.data,'$.input')),''),
      NULLIF(trim(json_extract(dep.data,'$.quote.text')),''),
      json_extract(dep.data,'$.attachments[0].name'),
      json_extract(dep.data,'$.references[0].name'),
      ''
    ), 1, 120),
    'status', dep.status,
    'blocked', json(CASE
      WHEN dep.status IN ('failed','interrupted','cancelled','unknown','paused') THEN 'true'
      WHEN dep.status='queued' AND (
        COALESCE(json_extract(ds.data,'$.queuePaused'),0)=1
        OR EXISTS(
          WITH RECURSIVE upstream(id) AS (
            SELECT rd2.after_run_id FROM run_dependencies rd2 WHERE rd2.run_id=dep.id
            UNION
            SELECT rd3.after_run_id FROM run_dependencies rd3 JOIN upstream u ON rd3.run_id=u.id
          )
          SELECT 1 FROM upstream u
          JOIN runs ur ON ur.id=u.id
          JOIN sessions us ON us.id=ur.session_id
          WHERE ur.status IN ('failed','interrupted','cancelled','unknown','paused')
             OR (ur.status='queued' AND COALESCE(json_extract(us.data,'$.queuePaused'),0)=1)
        )
      ) THEN 'true'
      ELSE 'false'
    END)
  ) AS dep_json
  FROM run_dependencies rd
  JOIN runs dep ON dep.id = rd.after_run_id
  JOIN sessions ds ON ds.id = dep.session_id
  JOIN chats dc ON dc.id = dep.chat_id
  WHERE rd.run_id = r.id
  ORDER BY rd.rowid
))`

const RunWithWaitingOn = `CASE WHEN EXISTS(SELECT 1 FROM run_dependencies rd WHERE rd.run_id=r.id) THEN json_set(` + RunWithChannelReceipt + `,'$.waitingOn',json(` + runWaitingOnExpr + `)) ELSE ` + RunWithChannelReceipt + ` END`

const RunWithOverviewFields = `CASE WHEN r.status IN ('starting','running','waiting_user','cancelling','unknown','queued','paused') THEN json_set(` + RunWithWaitingOn + `,'$.scopePaths',json(COALESCE((SELECT json_group_array(root.value->>'path') FROM sessions rs, json_each(rs.data,'$.roots') root WHERE rs.id=r.session_id),'[]'))) ELSE ` + RunWithWaitingOn + ` END`

func resolveChatRevealPosition(ctx context.Context, tx *sql.Tx, chatID, targetID string) (int64, error) {
	var position int64
	err := tx.QueryRowContext(ctx, `SELECT position FROM comparisons WHERE chat_id=?1 AND id=?2
UNION ALL SELECT COALESCE(CASE
  WHEN s.kind='main' THEN target.position
  WHEN s.data->>'$.comparison.chatId'=?1 THEN (SELECT position FROM comparisons WHERE chat_id=?1 AND id=s.data->>'$.comparison.id')
  WHEN s.data->>'$.sourceRunId' IS NOT NULL THEN (SELECT position FROM runs WHERE chat_id=?1 AND id=s.data->>'$.sourceRunId')
  ELSE (SELECT MIN(position) FROM runs WHERE session_id=s.id AND status NOT IN ('steering','steered','cancelled'))
END,0) FROM (
  SELECT id AS session_id, NULL AS position FROM sessions WHERE id=?2 AND kind='topic'
  UNION ALL SELECT session_id,position FROM runs WHERE id=?2 AND position IS NOT NULL AND status NOT IN ('steering','steered','cancelled')
) target JOIN sessions s ON s.id=target.session_id WHERE s.chat_id=?1
LIMIT 1`, chatID, targetID).Scan(&position)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return position, err
}

func (s *Store) ChatPage(ctx context.Context, chatID string, before int64, limit int) (model.ChatView, error) {
	return s.ChatPageWithOptions(ctx, chatID, before, limit, PageOptions{})
}

func (s *Store) ChatPageWithOptions(ctx context.Context, chatID string, before int64, limit int, opts PageOptions) (model.ChatView, error) {
	tx, err := s.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return model.ChatView{Sessions: []model.Session{}, Entries: []model.TimelineEntry{}, Runs: []model.Run{}, Requests: []model.Request{}}, err
	}
	defer tx.Rollback()
	v, err := s.ChatPageTx(ctx, tx, chatID, before, limit, opts)
	if err != nil {
		return v, err
	}
	return v, tx.Commit()
}

func (s *Store) ChatPageTx(ctx context.Context, tx *sql.Tx, chatID string, before int64, limit int, opts PageOptions) (model.ChatView, error) {
	v := model.ChatView{Sessions: []model.Session{}, Entries: []model.TimelineEntry{}, Runs: []model.Run{}, Requests: []model.Request{}}
	var err error
	v.Chat, err = Get[model.Chat](ctx, tx, "SELECT "+ChatDisplayData+" FROM chats WHERE id=?", chatID)
	if err != nil {
		return v, err
	}
	var target int64
	if opts.ThroughID != "" {
		target, err = resolveChatRevealPosition(ctx, tx, chatID, opts.ThroughID)
		if err != nil {
			return v, err
		}
	}
	window, err := readHistoryWindow(ctx, tx, chatHistoryPositions, chatID, before, opts.After, target, limit)
	if err != nil {
		return v, err
	}
	v.HasMore, v.NextAfter = window.nextBefore != 0, window.nextAfter
	// A comparison takes one position in its source Chat. Its local Topic is
	// represented by that entry. Other Agents retain their normal Topic entries.
	// A Topic created from a turn is represented by the action on that turn.
	rows, err := tx.QueryContext(ctx, `SELECT r.position, s.kind, `+RunWithWaitingOn+`, s.data,
CASE WHEN s.kind='main' THEN COALESCE((
  SELECT topic.id FROM sessions topic
  WHERE topic.kind='topic' AND json_extract(topic.data,'$.sourceRunId') IS NOT NULL
    AND json_extract(topic.data,'$.sourceRunId')=r.id AND topic.chat_id=r.chat_id
  LIMIT 1
),'') ELSE '' END
FROM runs r JOIN sessions s ON r.session_id=s.id
LEFT JOIN channel_deliveries d ON d.run_id=r.id AND d.part='answer'
`+chatHistoryFilter+` UNION ALL SELECT position,'comparison',data,'',''`+comparisonHistoryFrom+
		" ORDER BY 1 DESC", chatID, window.first, window.last)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	type entry struct {
		position                               int64
		kind, data, sessionData, sourceTopicID string
	}
	entries := make([]entry, 0)
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.position, &e.kind, &e.data, &e.sessionData, &e.sourceTopicID); err != nil {
			return v, err
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return v, err
	}
	if err := rows.Close(); err != nil {
		return v, err
	}
	sessions := map[string]model.Session{}
	main, err := Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE chat_id=? AND kind='main'", chatID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return v, err
	}
	topicIDs := make([]string, 0)
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		if entry.kind == "comparison" {
			var comparison model.Comparison
			if err := json.Unmarshal([]byte(entry.data), &comparison); err != nil {
				return v, err
			}
			v.Entries = append(v.Entries, model.TimelineEntry{Kind: entry.kind, Sequence: entry.position, ComparisonID: comparison.ID})
			v.Comparisons = append(v.Comparisons, comparison)
			continue
		}
		run, err := unmarshalRun(entry.data, opts.LazySteps)
		if err != nil {
			return v, err
		}
		session, ok := sessions[run.SessionID]
		if !ok {
			if run.SessionID == main.ID {
				session = main
			} else if err := json.Unmarshal([]byte(entry.sessionData), &session); err != nil {
				return v, err
			}
			v.Sessions = append(v.Sessions, session)
			sessions[run.SessionID] = session
		}
		if session.Kind == "topic" {
			topicIDs = append(topicIDs, session.ID)
		}
		v.Entries = append(v.Entries, model.TimelineEntry{SessionID: session.ID, RunID: run.ID, Kind: session.Kind, Sequence: run.Sequence, SourceTopicID: entry.sourceTopicID})
		v.Runs = append(v.Runs, run)
	}
	if _, seen := sessions[main.ID]; main.ID != "" && !seen {
		v.Sessions = append(v.Sessions, main)
	}
	if err := populateTopicReplies(ctx, tx, v.Entries, topicIDs); err != nil {
		return v, err
	}
	if !opts.LazyToolOutputs {
		if err := HydrateRunsToolOutputs(ctx, tx, v.Runs); err != nil {
			return v, err
		}
	}
	if opts.IncludeTopicPreviews && len(topicIDs) > 0 {
		previews, err := s.loadTopicPreviews(ctx, tx, v.Entries, opts)
		if err != nil {
			return v, err
		}
		v.TopicPreviews = previews
	}
	s.LiveText.overlayRuns(v.Runs)
	v.Requests, err = pageRequests(ctx, tx, chatID, "", v.Runs)
	if err != nil {
		return v, err
	}
	cursor, err := s.CurrentCursorTx(ctx, tx)
	if err != nil {
		return v, err
	}
	v.Cursor = cursor.Sequence
	v.SyncCursor = &cursor
	return v, nil
}
