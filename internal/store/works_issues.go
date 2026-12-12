package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const WorksIssuesMigratedKey = "works_issues_migrated_v2"
const WorksNoteIssuesMigratedKey = "works_note_issues_migrated_v2"

const worksIssuesDDL = `
CREATE TABLE IF NOT EXISTS issues(
  id TEXT PRIMARY KEY,
  source_kind TEXT NOT NULL CHECK(source_kind IN ('manual','note','external','automation')),
  source_id TEXT REFERENCES task_sources(id) ON DELETE SET NULL,
  external_id TEXT,
  external_ref TEXT NOT NULL DEFAULT '',
  external_url TEXT NOT NULL DEFAULT '',
  external_kind TEXT NOT NULL DEFAULT '',
  external_state TEXT NOT NULL DEFAULT '',
  in_scope INTEGER NOT NULL DEFAULT 1,
  note_id TEXT NOT NULL DEFAULT '',
  note_task_id TEXT NOT NULL DEFAULT '',
  automation_id TEXT NOT NULL DEFAULT '',
  origin_run_id TEXT NOT NULL DEFAULT '',
  origin_json TEXT NOT NULL DEFAULT '',
  dedupe_scope TEXT NOT NULL DEFAULT '',
  dedupe_key TEXT,
  input_hash TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL,
  body TEXT NOT NULL DEFAULT '',
  summary TEXT NOT NULL DEFAULT '',
  local_note TEXT NOT NULL DEFAULT '',
  meta_json TEXT NOT NULL DEFAULT '[]',
  project TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'todo' CHECK(status IN ('triage','todo','in_progress','in_review','done','cancelled')),
  priority TEXT NOT NULL DEFAULT '' CHECK(priority IN ('','urgent','high','medium','low')),
  assignee_agent_id TEXT REFERENCES agents(id) ON DELETE SET NULL,
  created_by_agent_id TEXT NOT NULL DEFAULT '',
  due_at INTEGER NOT NULL DEFAULT 0,
  due_date TEXT NOT NULL DEFAULT '',
  local_due_override INTEGER NOT NULL DEFAULT 0,
  remind_offsets_json TEXT,
  fired_due_at INTEGER NOT NULL DEFAULT 0,
  fired_offsets_json TEXT NOT NULL DEFAULT '[]',
  snoozed_until INTEGER NOT NULL DEFAULT 0,
  session_id TEXT REFERENCES sessions(id) ON DELETE SET NULL,
  accepted INTEGER NOT NULL DEFAULT 0,
  archived INTEGER NOT NULL DEFAULT 0,
  deleted INTEGER NOT NULL DEFAULT 0,
  delete_reason TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE(source_id, external_id),
  UNIQUE(dedupe_scope, dedupe_key)
);
CREATE TABLE IF NOT EXISTS issue_queue(
  id TEXT PRIMARY KEY,
  issue_id TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
  agent_id TEXT NOT NULL REFERENCES agents(id),
  input_hash TEXT NOT NULL,
  position INTEGER NOT NULL,
  dispatch_mode TEXT NOT NULL DEFAULT '' CHECK(dispatch_mode IN ('','execute','plan','clarify')),
  dispatch_json TEXT NOT NULL DEFAULT '{}',
  state TEXT NOT NULL CHECK(state IN ('queued','withdrawn','started')),
  error TEXT NOT NULL DEFAULT '',
  started_at INTEGER NOT NULL DEFAULT 0,
  run_id TEXT REFERENCES runs(id) ON DELETE SET NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS one_queued_issue ON issue_queue(issue_id) WHERE state='queued';
CREATE INDEX IF NOT EXISTS issue_queue_order ON issue_queue(agent_id,position) WHERE state='queued';
CREATE INDEX IF NOT EXISTS issue_queue_starts ON issue_queue(agent_id,started_at) WHERE state='started';
CREATE INDEX IF NOT EXISTS issue_queue_run ON issue_queue(run_id) WHERE run_id IS NOT NULL;
`

func createWorksIssuesIndexes(tx *sql.Tx) error {
	_, err := tx.Exec(`
CREATE INDEX IF NOT EXISTS issues_status ON issues(status) WHERE deleted=0;
CREATE INDEX IF NOT EXISTS issues_due ON issues(due_at) WHERE due_at>0 AND deleted=0;
`)
	return err
}

// upgradeTaskSourcesForIssuesTx widens v0.2.x task_sources.intake_mode CHECK
// constraint to allow 'auto_assign' while preserving every row and foreign key.
// Callers must run this inside a DisableForeignKeys migration transaction.
func upgradeTaskSourcesForIssuesTx(ctx context.Context, tx *sql.Tx) error {
	var ddl string
	err := tx.QueryRowContext(ctx, "SELECT sql FROM sqlite_master WHERE type='table' AND name='task_sources'").Scan(&ddl)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && strings.Contains(ddl, "auto_assign")) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
CREATE TABLE task_sources_v2(
  id TEXT PRIMARY KEY,
  plugin_id TEXT NOT NULL REFERENCES plugins(id),
  contribution_id TEXT NOT NULL,
  target_id TEXT NOT NULL,
  name TEXT NOT NULL,
  summary TEXT NOT NULL DEFAULT '',
  sync_kind TEXT NOT NULL DEFAULT 'both' CHECK(sync_kind IN ('issue','pr','both')),
  intake_mode TEXT NOT NULL DEFAULT 'triage' CHECK(intake_mode IN ('triage','todo','auto_assign')),
  default_agent_id TEXT REFERENCES agents(id) ON DELETE SET NULL,
  auto_queue INTEGER NOT NULL DEFAULT 0,
  safe_plan_only INTEGER NOT NULL DEFAULT 1,
  config_json TEXT NOT NULL DEFAULT 'null',
  status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active','paused','removed')),
  cursor TEXT NOT NULL DEFAULT '',
  last_synced_at INTEGER NOT NULL DEFAULT 0,
  next_sync_at INTEGER NOT NULL DEFAULT 0,
  error TEXT NOT NULL DEFAULT '',
  lark_section_ids TEXT NOT NULL DEFAULT '[]',
  lark_excluded_task_ids TEXT NOT NULL DEFAULT '[]',
  lark_filters TEXT NOT NULL DEFAULT 'null',
  UNIQUE(plugin_id, contribution_id, target_id)
);
INSERT INTO task_sources_v2(
  id, plugin_id, contribution_id, target_id, name, summary, sync_kind,
  intake_mode, default_agent_id, auto_queue, safe_plan_only, config_json,
  status, cursor, last_synced_at, next_sync_at, error,
  lark_section_ids, lark_excluded_task_ids, lark_filters
)
SELECT
  id, plugin_id, contribution_id, target_id, name,
  COALESCE(summary,''), COALESCE(sync_kind,'both'),
  COALESCE(intake_mode,'triage'), default_agent_id,
  COALESCE(auto_queue,0), COALESCE(safe_plan_only,1),
  COALESCE(config_json,'null'), status, cursor, last_synced_at, next_sync_at, error,
  COALESCE(lark_section_ids,'[]'), COALESCE(lark_excluded_task_ids,'[]'), COALESCE(lark_filters,'null')
FROM task_sources;
DROP TABLE task_sources;
ALTER TABLE task_sources_v2 RENAME TO task_sources;
`)
	return err
}

func TableExists(q Queryer, name string) (bool, error) {
	var exists bool
	err := q.QueryRowContext(context.Background(), "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=?)", name).Scan(&exists)
	return exists, err
}

func dropLegacyWorksTablesTx(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		"DROP TABLE IF EXISTS work_items",
		"DROP TABLE IF EXISTS external_tasks",
		"DROP TABLE IF EXISTS task_triage",
		"DROP TABLE IF EXISTS task_deadlines",
		"DROP TABLE IF EXISTS task_queue",
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// DropLegacyWorksTables removes the 5 superseded v0.3.x Works tables once
// migration to unified issues/issue_queue has completed.
func (s *Store) DropLegacyWorksTables(ctx context.Context) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		return dropLegacyWorksTablesTx(ctx, tx)
	})
}

// migrateWorksToUnifiedIssuesTx migrates legacy v0.3.x Works tables (when present
// on disk) into unified issues and issue_queue inside a migration transaction.
func migrateWorksToUnifiedIssuesTx(ctx context.Context, tx *sql.Tx) error {
	var migrated string
	err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", WorksIssuesMigratedKey).Scan(&migrated)
	if err == nil && migrated == "1" {
		var noteMigrated string
		if tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", WorksNoteIssuesMigratedKey).Scan(&noteMigrated) == nil && noteMigrated == "1" {
			return dropLegacyWorksTablesTx(ctx, tx)
		}
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	nowISO := time.Now().UTC().Format(time.RFC3339Nano)
	hasWorkItems, err := TableExists(tx, "work_items")
		if err != nil {
			return err
		}
		hasExternalTasks, err := TableExists(tx, "external_tasks")
		if err != nil {
			return err
		}
		hasTaskTriage, err := TableExists(tx, "task_triage")
		if err != nil {
			return err
		}
		hasTaskDeadlines, err := TableExists(tx, "task_deadlines")
		if err != nil {
			return err
		}
		hasTaskQueue, err := TableExists(tx, "task_queue")
		if err != nil {
			return err
		}

		// Fresh database: no legacy tables exist. Mark migrated and avoid creating ghost tables.
		if !hasWorkItems && !hasExternalTasks && !hasTaskTriage && !hasTaskDeadlines && !hasTaskQueue {
			var hasAutoWorkItem bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM automation_runs WHERE work_item=1 AND run_id IS NOT NULL)").Scan(&hasAutoWorkItem); err != nil {
				return err
			}
			if !hasAutoWorkItem {
				_, err := tx.Exec("INSERT OR REPLACE INTO settings(key,value) VALUES(?, '1')", WorksIssuesMigratedKey)
				return err
			}
		}

		var hasLegacy bool
		if hasWorkItems {
			var ok bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM work_items)").Scan(&ok); err != nil {
				return err
			}
			hasLegacy = hasLegacy || ok
		}
		if hasExternalTasks {
			var ok bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM external_tasks)").Scan(&ok); err != nil {
				return err
			}
			hasLegacy = hasLegacy || ok
		}
		if !hasLegacy {
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM automation_runs WHERE work_item=1 AND run_id IS NOT NULL)").Scan(&hasLegacy); err != nil {
				return err
			}
		}
		if hasLegacy {
			if _, err := tx.Exec("DELETE FROM issue_queue; DELETE FROM issues WHERE source_kind IN ('manual','external','automation');"); err != nil {
				return err
			}
		}

		const taskSessionLookup = `(
  SELECT s.id AS session_id, json_extract(s.data,'$.taskId') AS task_id, json_extract(s.data,'$.agentId') AS agent_id
  FROM sessions s WHERE s.kind='topic' AND json_type(s.data,'$.taskId')='text'
  UNION ALL
  SELECT s.id AS session_id, json_extract(c.data,'$.taskId') AS task_id, c.agent_id AS agent_id
  FROM chats c JOIN sessions s ON s.chat_id=c.id AND s.kind='main' WHERE json_type(c.data,'$.taskId')='text'
)`
		triageSub := "(SELECT '' AS task_id, 0 AS accepted, 0 AS closed, '' AS disposition, 0 AS snoozed_until WHERE 0)"
		if hasTaskTriage {
			triageSub = "task_triage"
		}
		deadlinesSub := "(SELECT '' AS task_id, 0 AS due_at, '' AS due_date, NULL AS remind_offsets_json, 0 AS fired_due_at, '[]' AS fired_offsets_json, 0 AS snoozed_until WHERE 0)"
		if hasTaskDeadlines {
			deadlinesSub = "task_deadlines"
		}
		queueSub := "(SELECT '' AS id, '' AS task_id, '' AS agent_id, '' AS input_hash, 0 AS position, '{}' AS data, 'withdrawn' AS state, '' AS error, 0 AS started_at, NULL AS run_id WHERE 0)"
		if hasTaskQueue {
			queueSub = "task_queue"
		}

		// 1. Migrate manual & Agent-proposed work_items.
		if hasWorkItems {
			if _, err := tx.Exec(`
WITH ts AS `+taskSessionLookup+`,
latest_run AS (
  SELECT ts.task_id, ts.session_id, ts.agent_id,
    (SELECT r.status FROM runs r WHERE r.session_id=ts.session_id AND r.position IS NOT NULL
      AND r.status NOT IN ('steering','steered','cancelled')
      ORDER BY CASE WHEN r.status IN ('starting','running','waiting_user','cancelling','unknown') THEN 0 ELSE 1 END, r.position DESC LIMIT 1) AS run_status
  FROM ts GROUP BY ts.task_id
)
INSERT INTO issues(
  id, source_kind, origin_run_id, origin_json, dedupe_scope, dedupe_key, input_hash,
  title, body, summary, project, status, priority, assignee_agent_id, created_by_agent_id,
  due_at, due_date, local_due_override, remind_offsets_json, fired_due_at, fired_offsets_json,
  snoozed_until, session_id, accepted, archived, deleted, created_at, updated_at
)
SELECT
  w.id,
  'manual',
  COALESCE(json_extract(w.data,'$.origin.runId'),''),
  CASE WHEN json_type(w.data,'$.origin')='object' THEN json_extract(w.data,'$.origin') ELSE '' END,
  w.request_scope,
  NULLIF(w.request_key,''),
  w.input_hash,
  COALESCE(json_extract(w.data,'$.title'),'Untitled'),
  COALESCE(json_extract(w.data,'$.body'),''),
  substr(COALESCE(json_extract(w.data,'$.body'),''),1,512),
  COALESCE(json_extract(w.data,'$.project'),''),
  CASE
    WHEN COALESCE(json_extract(w.data,'$.done'),0)=1 THEN 'done'
    WHEN COALESCE(t.disposition,'')='todo' THEN 'todo'
    WHEN lr.run_status='completed' THEN 'in_review'
    WHEN lr.session_id IS NOT NULL OR EXISTS(SELECT 1 FROM `+queueSub+` q WHERE q.task_id=w.id AND q.state='queued') THEN 'in_progress'
    WHEN COALESCE(json_extract(w.data,'$.createdByAgentId'),'')<>'' AND COALESCE(t.accepted,0)=0 THEN 'triage'
    ELSE 'todo'
  END,
  CASE WHEN json_extract(w.data,'$.priority') IN ('urgent','high','medium','low') THEN json_extract(w.data,'$.priority') ELSE '' END,
  (SELECT a.id FROM agents a WHERE a.id=COALESCE(NULLIF(json_extract(w.data,'$.assigneeAgentId'),''), lr.agent_id)),
  COALESCE(json_extract(w.data,'$.createdByAgentId'),''),
  COALESCE(d.due_at,0),
  COALESCE(d.due_date,''),
  CASE WHEN COALESCE(d.due_at,0)>0 THEN 1 ELSE 0 END,
  d.remind_offsets_json,
  COALESCE(d.fired_due_at,0),
  COALESCE(d.fired_offsets_json,'[]'),
  MAX(COALESCE(t.snoozed_until,0), COALESCE(d.snoozed_until,0)),
  CASE WHEN COALESCE(t.disposition,'')='todo' THEN NULL ELSE lr.session_id END,
  CASE WHEN COALESCE(t.accepted,0)=1 OR COALESCE(t.disposition,'')='todo' THEN 1 ELSE 0 END,
  COALESCE(t.closed,0),
  CASE WHEN COALESCE(t.disposition,'')='deleted' THEN 1 ELSE 0 END,
  COALESCE(NULLIF(json_extract(w.data,'$.createdAt'),''), ?),
  COALESCE(NULLIF(json_extract(w.data,'$.createdAt'),''), ?)
FROM work_items w
LEFT JOIN `+triageSub+` t ON t.task_id=w.id
LEFT JOIN `+deadlinesSub+` d ON d.task_id=w.id
LEFT JOIN latest_run lr ON lr.task_id=w.id
ON CONFLICT(id) DO NOTHING
`, nowISO, nowISO); err != nil {
				return err
			}
		}

		// 2. Migrate synced external_tasks (preserving deleted/archived tombstones so re-sync never resurrects them).
		if hasExternalTasks {
			if _, err := tx.Exec(`
WITH ts AS `+taskSessionLookup+`,
latest_run AS (
  SELECT ts.task_id, ts.session_id, ts.agent_id,
    (SELECT r.status FROM runs r WHERE r.session_id=ts.session_id AND r.position IS NOT NULL
      AND r.status NOT IN ('steering','steered','cancelled')
      ORDER BY CASE WHEN r.status IN ('starting','running','waiting_user','cancelling','unknown') THEN 0 ELSE 1 END, r.position DESC LIMIT 1) AS run_status
  FROM ts GROUP BY ts.task_id
)
INSERT INTO issues(
  id, source_kind, source_id, external_id, external_ref, external_url, external_kind, external_state, in_scope,
  title, body, summary, meta_json, project, status, assignee_agent_id,
  due_at, due_date, local_due_override, remind_offsets_json, fired_due_at, fired_offsets_json,
  snoozed_until, session_id, accepted, archived, deleted, created_at, updated_at
)
SELECT
  e.id,
  'external',
  (SELECT s2.id FROM task_sources s2 WHERE s2.id=e.source_id),
  e.external_id,
  COALESCE(json_extract(e.data,'$.reference'),''),
  COALESCE(json_extract(e.data,'$.url'),''),
  COALESCE(json_extract(e.data,'$.kind'),''),
  COALESCE(json_extract(e.data,'$.state'),''),
  COALESCE(e.in_scope,1),
  COALESCE(json_extract(e.data,'$.title'),'Untitled'),
  COALESCE(json_extract(e.data,'$.body'),''),
  substr(COALESCE(json_extract(e.data,'$.body'),''),1,512),
  CASE WHEN json_type(e.data,'$.meta')='array' THEN json_extract(e.data,'$.meta') ELSE '[]' END,
  COALESCE(s.name,''),
  CASE
    WHEN e.done=1 THEN 'done'
    WHEN COALESCE(t.disposition,'')='todo' THEN 'todo'
    WHEN lr.run_status='completed' THEN 'in_review'
    WHEN lr.session_id IS NOT NULL OR EXISTS(SELECT 1 FROM `+queueSub+` q WHERE q.task_id=e.id AND q.state='queued') THEN 'in_progress'
    WHEN COALESCE(s.intake_mode,'triage')='triage' AND COALESCE(t.accepted,0)=0 THEN 'triage'
    ELSE 'todo'
  END,
  (SELECT a.id FROM agents a WHERE a.id=COALESCE(lr.agent_id, CASE WHEN s.intake_mode='auto_assign' THEN s.default_agent_id END)),
  CASE WHEN COALESCE(d.due_at,0)>0 THEN d.due_at ELSE COALESCE(json_extract(e.data,'$.dueAt'),0) END,
  CASE WHEN COALESCE(d.due_at,0)>0 THEN COALESCE(d.due_date,'') ELSE COALESCE(json_extract(e.data,'$.dueDate'),'') END,
  CASE WHEN COALESCE(d.due_at,0)>0 THEN 1 ELSE 0 END,
  d.remind_offsets_json,
  COALESCE(d.fired_due_at,0),
  COALESCE(d.fired_offsets_json,'[]'),
  MAX(COALESCE(t.snoozed_until,0), COALESCE(d.snoozed_until,0)),
  CASE WHEN COALESCE(t.disposition,'')='todo' THEN NULL ELSE lr.session_id END,
  CASE WHEN COALESCE(t.accepted,0)=1 OR COALESCE(t.disposition,'')='todo' THEN 1 ELSE 0 END,
  COALESCE(t.closed,0),
  CASE WHEN COALESCE(t.disposition,'')='deleted' THEN 1 ELSE 0 END,
  ?,
  ?
FROM external_tasks e
LEFT JOIN task_sources s ON s.id=e.source_id
LEFT JOIN `+triageSub+` t ON t.task_id=e.id
LEFT JOIN `+deadlinesSub+` d ON d.task_id=e.id
LEFT JOIN latest_run lr ON lr.task_id=e.id
ON CONFLICT(id) DO NOTHING
`, nowISO, nowISO); err != nil {
				return err
			}
		}

		// 3. Migrate automation_runs with work_item=1.
		if _, err := tx.Exec(`
INSERT INTO issues(
  id, source_kind, automation_id, origin_run_id,
  title, status, assignee_agent_id,
  due_at, due_date, local_due_override, remind_offsets_json, fired_due_at, fired_offsets_json,
  snoozed_until, session_id, archived, deleted, created_at, updated_at
)
SELECT
  ar.id,
  'automation',
  ar.automation_id,
  COALESCE(ar.run_id,''),
  COALESCE(NULLIF(ar.name,''),'Automation'),
  CASE
    WHEN ar.done=1 THEN 'done'
    WHEN r.status='completed' THEN 'in_review'
    ELSE 'in_progress'
  END,
  (SELECT a.id FROM agents a WHERE a.id=COALESCE(NULLIF(ar.agent_id,''), r.agent_id)),
  COALESCE(d.due_at,0),
  COALESCE(d.due_date,''),
  CASE WHEN COALESCE(d.due_at,0)>0 THEN 1 ELSE 0 END,
  d.remind_offsets_json,
  COALESCE(d.fired_due_at,0),
  COALESCE(d.fired_offsets_json,'[]'),
  MAX(COALESCE(t.snoozed_until,0), COALESCE(d.snoozed_until,0)),
  (SELECT s.id FROM sessions s WHERE s.id=r.session_id),
  COALESCE(t.closed,0),
  CASE WHEN COALESCE(t.disposition,'')='deleted' THEN 1 ELSE 0 END,
  COALESCE(NULLIF(ar.created_at,''), ?),
  COALESCE(NULLIF(ar.created_at,''), ?)
FROM automation_runs ar
JOIN runs r ON r.id=ar.run_id
LEFT JOIN `+triageSub+` t ON t.task_id=ar.id
LEFT JOIN `+deadlinesSub+` d ON d.task_id=ar.id
WHERE ar.work_item=1
ON CONFLICT(id) DO NOTHING
`, nowISO, nowISO); err != nil {
			return err
		}

		// 4. Migrate task_queue into issue_queue for migrated issues.
		if hasTaskQueue {
			if _, err := tx.Exec(`
INSERT INTO issue_queue(
  id, issue_id, agent_id, input_hash, position, dispatch_mode, dispatch_json, state, error, started_at, run_id
)
SELECT
  q.id, q.task_id, q.agent_id, q.input_hash, q.position, '', q.data, q.state, q.error, q.started_at,
  (SELECT r.id FROM runs r WHERE r.id=q.run_id)
FROM task_queue q
WHERE EXISTS(SELECT 1 FROM issues i WHERE i.id=q.task_id)
  AND EXISTS(SELECT 1 FROM agents a WHERE a.id=q.agent_id)
ON CONFLICT(id) DO NOTHING
`); err != nil {
				return err
			}
		}

	if _, err := tx.Exec("DROP TABLE IF EXISTS work_items; DROP TABLE IF EXISTS external_tasks;"); err != nil {
		return err
	}
	_, err = tx.Exec("INSERT OR REPLACE INTO settings(key,value) VALUES(?, '1')", WorksIssuesMigratedKey)
	return err
}
