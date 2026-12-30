package store

import (
	"context"
	"database/sql"

	"lever/internal/sqlitedb"
)

// CurrentSchemaVersion is the current lever.db schema version.
// Version 6 was previously stamped by legacy message-title backfill; version 7
// is the first unified numbered migration managed by internal/sqlitedb; version 8
// adds materialized per-root turn diff storage so turn snapshots never write to
// user Git repositories; version 9 ensures remote_push_devices.notify_alerts
// exists on databases upgraded before that column was added to v7.
// Version 10 adds cloud account and expiry metadata to trusted controllers.
// Version 11 persists outstanding recipients of multi-target event batches.
// Version 12 records SSH sharing consent per peer and personal account.
// Version 13 persists automation_runs.snoozed_until for cross-device pending snooze sync.
// Version 14 indexes current notification revisions across automation runs.
// Version 15 adds decision audit columns to issues and project binding to task_sources.
// Version 16 reconciles any previously queued issues back to todo and drops issue_queue.
// Version 17 adds session_pr_watches and pr_watch_alerts for GitHub/GitLab PR/MR Watch tracking.
// Version 18 adds persistent channel inbound deduplication, catch-up cursors,
// generic bot channel delivery metadata, and channel_deliveries.context_ready.
// Version 19 adds automations.bound_session_id and automations.bound_sessions
// for canonical main-chat Topic bindings.
// Version 20 converges legacy non-shared Topics onto each Agent's canonical
// direct user main Chat and backfills per-session source/channel attribution.
// Version 21 adds delegation_runs.child_read_by_user and a wake_run_id index
// for bidirectional read synchronization between background Topics and main Chat receipts.
// Version 22 rebuilds run_messages without redundant text storage, switches to a
// unified contentless FTS5 index with dual-track CJK/identifier tokenization, and
// adds note_search_docs/note_search_fts for indexed note search.
// Version 23 added session_recaps for idle session return recaps (removed in v24).
// Version 24 drops the removed session_recaps table.
// Version 25 adds durable entity sync change watermarks and idempotent client mutation tracking.
const CurrentSchemaVersion = 25

// OpenOptions customizes Store.OpenWithOptions behavior.
type OpenOptions struct {
	OnMigrationProgress func(sqlitedb.MigrationProgress)
}

func storeMigrateOptions(dbPath string, onProgress func(sqlitedb.MigrationProgress)) sqlitedb.MigrateOptions {
	return sqlitedb.MigrateOptions{
		Label:        "Lever",
		DBPath:       dbPath,
		FreshVersion: CurrentSchemaVersion,
		FreshName:    "init_v25",
		InitFresh:    initFreshStore,
		Migrations: []sqlitedb.Migration{
			{
				Version:            6,
				Name:               "legacy_v0_5_baseline",
				DisableForeignKeys: true,
				Up:                 migrateLegacyV05Baseline,
			},
			{
				Version: 7,
				Name:    "v0_6_unified_storage",
				Up:      migrateV06UnifiedStorage,
			},
			{
				Version: 8,
				Name:    "v0_6_materialized_turn_diffs",
				Up:      migrateV06MaterializedTurnDiffs,
			},
			{
				Version: 9,
				Name:    "v0_6_push_notify_alerts",
				Up:      migrateV06PushNotifyAlerts,
			},
			{
				Version: 10,
				Name:    "v0_6_trusted_controller_metadata",
				Up:      migrateTrustedControllerMetadata,
			},
			{
				Version: 11,
				Name:    "automation_event_deliveries",
				Up:      migrateAutomationEventDeliveries,
			},
			{
				Version: 12,
				Name:    "remote_ssh_shares",
				Up: func(ctx context.Context, tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, remoteSSHSharesDDL)
					return err
				},
			},
			{
				Version: 13,
				Name:    "automation_run_snooze",
				Up:      migrateAutomationRunSnooze,
			},
			{Version: 14, Name: "automation_followups", Up: func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, automationFollowDDL)
				return err
			},
			},
			{
				Version: 15,
				Name:    "works_decision_and_project_binding",
				Up:      migrateWorksDecisionAndProjectBinding,
			},
			{
				Version: 16,
				Name:    "remove_issue_queue",
				Up:      reconcileRemovedIssueQueueTx,
			},
			{
				Version: 17,
				Name:    "session_pr_watches",
				Up: func(ctx context.Context, tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, sessionPRWatchesDDL)
					return err
				},
			},
			{
				Version: 18,
				Name:    "channel_reliability_and_bot_channels",
				Up:      migrateChannelReliability,
			},
			{
				Version: 19,
				Name:    "automation_bound_sessions",
				Up:      migrateAutomationBoundSessions,
			},
			{
				Version: 20,
				Name:    "converge_topics_to_canonical_main_chat",
				Up:      migrateConvergeTopicsToCanonicalMainChat,
			},
			{
				Version: 21,
				Name:    "delegation_child_read_by_user",
				Up:      migrateDelegationChildReadByUser,
			},
			{
				Version: 22,
				Name:    "unified_contentless_search_index",
				Up:      migrateUnifiedSearchV22,
			},
			{
				Version: 23,
				Name:    "session_recaps",
				Up: func(ctx context.Context, tx *sql.Tx) error {
					return nil
				},
			},
			{
				Version: 24,
				Name:    "drop_session_recaps",
				Up: func(ctx context.Context, tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS session_recaps`)
					return err
				},
			},
			{
				Version: 25,
				Name:    "sync_state_v25",
				Up:      migrateSyncStateV25,
			},
		},
		OnProgress: onProgress,
	}
}

const automationFollowDDL = `CREATE TABLE IF NOT EXISTS automation_followups(
  automation_id TEXT NOT NULL REFERENCES automations(id) ON DELETE CASCADE,
  target_id TEXT NOT NULL, agent_id TEXT NOT NULL,
  item_key TEXT NOT NULL, run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  data TEXT NOT NULL, PRIMARY KEY(automation_id,target_id,agent_id,item_key)
);
CREATE INDEX IF NOT EXISTS followups_run ON automation_followups(run_id);`

const runChangeDiffsDDL = `CREATE TABLE IF NOT EXISTS run_change_diffs(
  run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  root_id TEXT NOT NULL,
  encoding TEXT NOT NULL DEFAULT 'gzip',
  patch BLOB NOT NULL,
  size_bytes INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(run_id, root_id)
);
CREATE INDEX IF NOT EXISTS run_change_diffs_created ON run_change_diffs(created_at);`

const perfIndexesDDL = `CREATE INDEX IF NOT EXISTS chats_agent ON chats(agent_id);
CREATE INDEX IF NOT EXISTS sessions_activity ON sessions(chat_id) WHERE activity IS NOT NULL;
CREATE INDEX IF NOT EXISTS issues_session ON issues(session_id) WHERE session_id IS NOT NULL AND deleted=0;
CREATE INDEX IF NOT EXISTS issues_origin_run ON issues(origin_run_id) WHERE origin_run_id<>'' AND deleted=0;
CREATE INDEX IF NOT EXISTS issues_source_kind ON issues(source_kind) WHERE deleted=0 OR delete_reason='note_trashed';
CREATE INDEX IF NOT EXISTS runs_session_active_status ON runs(session_id, status, sequence) WHERE status IN ('starting','running','waiting_user','cancelling','unknown','queued','steering');
CREATE INDEX IF NOT EXISTS delegations_parent_session ON delegations(json_extract(data,'$.parentSessionId')) WHERE json_type(data,'$.parentSessionId')='text';`

// Only one batch per automation can be in flight. Keep its inbox rows until
// all recipients have accepted. Changing the source clears both together.
const automationEventDeliveriesDDL = `CREATE TABLE IF NOT EXISTS automation_event_deliveries(
  automation_id TEXT NOT NULL REFERENCES automations(id),
  target_id TEXT NOT NULL, agent_id TEXT NOT NULL,
  through_id INTEGER NOT NULL REFERENCES automation_events(id) ON DELETE CASCADE,
  target_count INTEGER NOT NULL, error TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(automation_id, target_id)
);
CREATE INDEX IF NOT EXISTS automation_delivery_event ON automation_event_deliveries(through_id);`

func migrateAutomationEventDeliveries(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, automationEventDeliveriesDDL); err != nil {
		return err
	}
	// Legacy runs have no link to inbox IDs. If the last accepted batch
	// starts with the still-pending inbox head, pause for review. Matching
	// text is a warning only, never evidence to consume an event.
	_, err := tx.ExecContext(ctx, `UPDATE automations AS a SET state='paused',
error='Some targets may already have received pending events before the upgrade. Review history before resuming. Resuming will send the batch to all enabled targets.'
WHERE a.state='active' AND json_extract(a.data,'$.trigger.kind')='event'
  AND json_array_length(a.data,'$.targets')>1
  AND (SELECT r.event_payload->0 FROM automation_runs r WHERE r.automation_id=a.id AND r.trigger='event'
      AND r.event_payload<>'' ORDER BY r.rowid DESC LIMIT 1)
    = (SELECT json(e.payload) FROM automation_events e WHERE e.automation_id=a.id AND e.payload IS NOT NULL ORDER BY e.id LIMIT 1)
  AND NOT EXISTS (SELECT 1 FROM automation_event_deliveries d WHERE d.automation_id=a.id)`)
	return err
}

const sessionPRWatchesDDL = `CREATE TABLE IF NOT EXISTS session_pr_watches(
  session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
  chat_id TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
  agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  provider TEXT NOT NULL,
  host TEXT NOT NULL,
  repo TEXT NOT NULL,
  pr_number INTEGER NOT NULL,
  head_sha TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'open',
  enabled INTEGER NOT NULL DEFAULT 1,
  next_poll_at INTEGER NOT NULL DEFAULT 0,
  consecutive_failures INTEGER NOT NULL DEFAULT 0,
  paused_reason TEXT NOT NULL DEFAULT '',
  data TEXT NOT NULL DEFAULT '{}',
  updated_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS session_pr_watches_due ON session_pr_watches(next_poll_at) WHERE enabled=1;
CREATE TABLE IF NOT EXISTS pr_watch_alerts(
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  chat_id TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
  agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  dedupe_key TEXT NOT NULL,
  kind TEXT NOT NULL,
  head_sha TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'open' CHECK(status IN ('open','sent','resolved')),
  data TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE(session_id, dedupe_key)
);
CREATE INDEX IF NOT EXISTS pr_watch_alerts_status ON pr_watch_alerts(status, updated_at);
CREATE INDEX IF NOT EXISTS pr_watch_alerts_session ON pr_watch_alerts(session_id, status);`

const channelReliabilityDDL = `CREATE TABLE IF NOT EXISTS channel_inbound_dedup(
  channel TEXT NOT NULL,
  binding_id TEXT NOT NULL,
  remote_msg_id TEXT NOT NULL,
  expires_at INTEGER NOT NULL,
  PRIMARY KEY(channel, binding_id, remote_msg_id)
);
CREATE INDEX IF NOT EXISTS channel_inbound_dedup_expires ON channel_inbound_dedup(expires_at);
CREATE TABLE IF NOT EXISTS channel_cursors(
  binding_id TEXT NOT NULL,
  remote_chat_id TEXT NOT NULL,
  last_position INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(binding_id, remote_chat_id)
);
CREATE TABLE IF NOT EXISTS bot_channel_delivery_meta(
  run_id TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
  plugin_id TEXT NOT NULL,
  data TEXT NOT NULL
);`

func migrateChannelReliability(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, channelReliabilityDDL); err != nil {
		return err
	}
	var hasContextReady bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('channel_deliveries') WHERE name='context_ready')").Scan(&hasContextReady); err != nil {
		return err
	}
	if !hasContextReady {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE channel_deliveries ADD COLUMN context_ready INTEGER NOT NULL DEFAULT 1"); err != nil {
			return err
		}
	}
	return nil
}

func migrateAutomationBoundSessions(ctx context.Context, tx *sql.Tx) error {
	for _, col := range []struct {
		name string
		ddl  string
	}{
		{"bound_session_id", "ALTER TABLE automations ADD COLUMN bound_session_id TEXT"},
		{"bound_sessions", "ALTER TABLE automations ADD COLUMN bound_sessions TEXT NOT NULL DEFAULT '{}'"},
	} {
		var hasCol bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('automations') WHERE name=?)", col.name).Scan(&hasCol); err != nil {
			return err
		}
		if !hasCol {
			if _, err := tx.ExecContext(ctx, col.ddl); err != nil {
				return err
			}
		}
	}
	return nil
}

func migrateDelegationChildReadByUser(ctx context.Context, tx *sql.Tx) error {
	var hasCol bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('delegation_runs') WHERE name='child_read_by_user')").Scan(&hasCol); err != nil {
		return err
	}
	if !hasCol {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE delegation_runs ADD COLUMN child_read_by_user INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS delegation_runs_wake_run ON delegation_runs(wake_run_id) WHERE wake_run_id<>''")
	return err
}

func initFreshStore(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, freshStoreDDL+lateCoreTablesDDL+automationEventDeliveriesDDL+automationFollowDDL+sessionPRWatchesDDL+channelReliabilityDDL); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, runChangeDiffsDDL); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, perfIndexesDDL); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, remoteCoreSchema+remoteSSHSharesDDL); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, remoteViewsDDL); err != nil {
		return err
	}
	if err := initSyncStateFreshTx(ctx, tx); err != nil {
		return err
	}
	return initUnifiedSearchFreshTx(ctx, tx)
}

// migrateLegacyV05Baseline upgrades pre-v0.5 databases (user_version < 6) up
// through the v0.5 schema baseline, including note_handovers nullability,
// task_sources CHECK widening, runs.position, activity backfill, and title repair.
func migrateLegacyV05Baseline(ctx context.Context, tx *sql.Tx) error {
	if err := applyLegacyCoreSchema(ctx, tx); err != nil {
		return err
	}
	if err := upgradeTaskSourcesForIssuesTx(ctx, tx); err != nil {
		return err
	}
	if err := backfillActivityTx(ctx, tx); err != nil {
		return err
	}
	return backfillMessageTitles(tx)
}

// migrateV06UnifiedStorage upgrades v0.5.x (user_version = 6) and older
// databases to the unified v0.6 schema: late additive columns, unified issues,
// remote schema & legacy peer checkpoint cleanup, tool output offload, and
// message FTS5 indexing.
func migrateV06UnifiedStorage(ctx context.Context, tx *sql.Tx) error {
	if err := addStoreColumns(tx); err != nil {
		return err
	}
	// Legacy databases could already be stamped v6 before these tables existed.
	if _, err := tx.ExecContext(ctx, worksIssuesDDL+lateCoreTablesDDL); err != nil {
		return err
	}
	if err := createWorksIssuesIndexes(tx); err != nil {
		return err
	}
	if err := migrateWorksToUnifiedIssuesTx(ctx, tx); err != nil {
		return err
	}
	if err := initRemoteSchemaTx(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, perfIndexesDDL); err != nil {
		return err
	}
	if err := extractToolOutputsTx(ctx, tx); err != nil {
		return err
	}
	return initMessageSearchV7Tx(ctx, tx)
}

func migrateV06MaterializedTurnDiffs(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, runChangeDiffsDDL)
	return err
}

func migrateAutomationRunSnooze(ctx context.Context, tx *sql.Tx) error {
	var hasSnoozed bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('automation_runs') WHERE name='snoozed_until')").Scan(&hasSnoozed); err != nil {
		return err
	}
	if !hasSnoozed {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE automation_runs ADD COLUMN snoozed_until INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	return nil
}

func migrateWorksDecisionAndProjectBinding(ctx context.Context, tx *sql.Tx) error {
	for _, col := range []struct {
		table string
		name  string
		ddl   string
	}{
		{"issues", "resolution", "ALTER TABLE issues ADD COLUMN resolution TEXT NOT NULL DEFAULT ''"},
		{"issues", "decision_reason", "ALTER TABLE issues ADD COLUMN decision_reason TEXT NOT NULL DEFAULT ''"},
		{"issues", "duplicate_of_issue_id", "ALTER TABLE issues ADD COLUMN duplicate_of_issue_id TEXT NOT NULL DEFAULT ''"},
		{"issues", "resolved_at", "ALTER TABLE issues ADD COLUMN resolved_at TEXT NOT NULL DEFAULT ''"},
		{"task_sources", "project_id", "ALTER TABLE task_sources ADD COLUMN project_id TEXT NOT NULL DEFAULT ''"},
	} {
		var hasCol bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('"+col.table+"') WHERE name=?)", col.name).Scan(&hasCol); err != nil {
			return err
		}
		if !hasCol {
			if _, err := tx.ExecContext(ctx, col.ddl); err != nil {
				return err
			}
		}
	}
	return nil
}

func migrateV06PushNotifyAlerts(ctx context.Context, tx *sql.Tx) error {
	var hasNotifyAlerts bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('remote_push_devices') WHERE name='notify_alerts')").Scan(&hasNotifyAlerts); err != nil {
		return err
	}
	if !hasNotifyAlerts {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE remote_push_devices ADD COLUMN notify_alerts INTEGER NOT NULL DEFAULT 1"); err != nil {
			return err
		}
	}
	return nil
}

func migrateTrustedControllerMetadata(ctx context.Context, tx *sql.Tx) error {
	for _, col := range []struct {
		name string
		ddl  string
	}{
		{"cloud_account_id", "ALTER TABLE remote_trusted_controllers ADD COLUMN cloud_account_id TEXT NOT NULL DEFAULT ''"},
		{"expires_at", "ALTER TABLE remote_trusted_controllers ADD COLUMN expires_at INTEGER NOT NULL DEFAULT 0"},
	} {
		var hasCol bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('remote_trusted_controllers') WHERE name=?)", col.name).Scan(&hasCol); err != nil {
			return err
		}
		if !hasCol {
			if _, err := tx.ExecContext(ctx, col.ddl); err != nil {
				return err
			}
		}
	}
	return nil
}

func applyLegacyCoreSchema(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, legacyCoreSchemaDDL+lateCoreTablesDDL); err != nil {
		return err
	}
	if err := addStoreColumns(tx); err != nil {
		return err
	}
	if err := createWorksIssuesIndexes(tx); err != nil {
		return err
	}
	var requiresAgent bool
	if err := tx.QueryRowContext(ctx, `SELECT "notnull" FROM pragma_table_info('note_handovers') WHERE name='agent_id'`).Scan(&requiresAgent); err != nil {
		return err
	}
	if requiresAgent {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE note_handovers ALTER COLUMN agent_id DROP NOT NULL"); err != nil {
			return err
		}
	}
	var hasSyncKind bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('task_sources') WHERE name='sync_kind')").Scan(&hasSyncKind); err != nil {
		return err
	}
	if !hasSyncKind {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE task_sources ADD COLUMN "+taskSourceSyncKindColumn); err != nil {
			return err
		}
	}
	var hasPosition bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_xinfo('runs') WHERE name='position')").Scan(&hasPosition); err != nil {
		return err
	}
	if !hasPosition {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE runs ADD COLUMN position INTEGER GENERATED ALWAYS AS (
  CASE WHEN json_extract(data,'$.superseded') THEN NULL
  ELSE COALESCE(NULLIF(json_extract(data,'$.sequence'),0),sequence) END
) VIRTUAL`); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, corePositionIndexesDDL)
	return err
}

const corePositionIndexesDDL = `DROP INDEX IF EXISTS automation_slot;
CREATE UNIQUE INDEX IF NOT EXISTS automation_slot_target ON automation_runs(automation_id, target_id, planned_at)
  WHERE trigger='schedule';
CREATE INDEX IF NOT EXISTS session_run_positions ON runs(session_id, position);
CREATE UNIQUE INDEX IF NOT EXISTS chat_run_positions ON runs(chat_id, position);
CREATE INDEX IF NOT EXISTS agent_run_positions ON runs(agent_id, position);
CREATE INDEX IF NOT EXISTS chat_title_runs ON chats(title_run_id) WHERE title_run_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS comparison_runs ON runs(session_id, sequence) WHERE json_type(data,'$.comparisonId') = 'text';`

const lateCoreTablesDDL = `
CREATE TABLE IF NOT EXISTS run_tool_outputs(
  run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  item_id TEXT NOT NULL,
  text TEXT NOT NULL,
  PRIMARY KEY(run_id, item_id)
);
CREATE TABLE IF NOT EXISTS provider_usage(
  provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
  config_dir TEXT NOT NULL, data TEXT NOT NULL,
  PRIMARY KEY(provider_id,config_dir)
);
CREATE TABLE IF NOT EXISTS mcp_servers(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS text_generators(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS plugin_kv(
  plugin_id TEXT NOT NULL REFERENCES plugins(id) ON DELETE CASCADE,
  key TEXT NOT NULL,
  value TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY(plugin_id,key)
);
CREATE TABLE IF NOT EXISTS channel_routes(
  channel TEXT NOT NULL,
  bot_id TEXT NOT NULL,
  route_kind TEXT NOT NULL CHECK(route_kind IN ('chat','session')),
  route_key TEXT NOT NULL,
  chat_id TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
  session_id TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL,
  PRIMARY KEY(channel, bot_id, route_kind, route_key)
);
CREATE INDEX IF NOT EXISTS channel_routes_session ON channel_routes(session_id) WHERE session_id<>'';
CREATE TABLE IF NOT EXISTS remote_delegation_runs(
  id TEXT PRIMARY KEY,
  delegation_id TEXT NOT NULL REFERENCES delegations(id) ON DELETE CASCADE,
  parent_session_id TEXT NOT NULL,
  parent_run_id TEXT NOT NULL REFERENCES runs(id),
  command_id TEXT NOT NULL UNIQUE,
  request_key TEXT NOT NULL,
  input_hash TEXT NOT NULL,
  turn INTEGER NOT NULL,
  hub_id TEXT NOT NULL,
  space_id TEXT NOT NULL,
  device_id TEXT NOT NULL,
  device_name TEXT NOT NULL DEFAULT '',
  agent_id TEXT NOT NULL,
  agent_name TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL DEFAULT '',
  chat_id TEXT NOT NULL DEFAULT '',
  session_id TEXT NOT NULL DEFAULT '',
  run_id TEXT NOT NULL DEFAULT '',
  provider TEXT NOT NULL DEFAULT '',
  model TEXT NOT NULL DEFAULT '',
  working_copy_id TEXT NOT NULL DEFAULT '',
  working_copy_name TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'starting',
  output TEXT NOT NULL DEFAULT '',
  summary TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '',
  requests TEXT NOT NULL DEFAULT '[]',
  auto_wake INTEGER NOT NULL DEFAULT 1,
  receipt_consumed INTEGER NOT NULL DEFAULT 0,
  wake_run_id TEXT NOT NULL DEFAULT '',
  pending_cancel INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE(parent_run_id, request_key)
);
CREATE INDEX IF NOT EXISTS remote_delegation_runs_parent_session ON remote_delegation_runs(parent_session_id, created_at);
CREATE INDEX IF NOT EXISTS remote_delegation_runs_delegation ON remote_delegation_runs(delegation_id, turn);
CREATE INDEX IF NOT EXISTS remote_delegation_runs_active ON remote_delegation_runs(status, pending_cancel);
CREATE TABLE IF NOT EXISTS script_decisions(
  id TEXT PRIMARY KEY,
  ref TEXT UNIQUE,
  status TEXT NOT NULL,
  created_at TEXT NOT NULL,
  data TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS script_decisions_status ON script_decisions(status, created_at);
`

const freshStoreDDL = `
CREATE TABLE settings(key TEXT PRIMARY KEY, value TEXT NOT NULL);
INSERT INTO settings(key,value) VALUES
  ('` + StarterAgentPending + `','1'),
  ('` + PermissionSetupPending + `','1'),
  ('` + WorksIssuesMigratedKey + `','1'),
  ('` + toolOutputsExtractedFlag + `','2'),
  ('` + messageSearchIndexedFlag + `','1');
CREATE TABLE agents(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE projects(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE skill_directories(path TEXT PRIMARY KEY);
CREATE TABLE removed_skill_directories(path TEXT PRIMARY KEY);
CREATE TABLE skill_subscriptions(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE working_copies(id TEXT PRIMARY KEY, agent_id TEXT NOT NULL REFERENCES agents(id), data TEXT NOT NULL);
CREATE INDEX agent_working_copies ON working_copies(agent_id);
CREATE TABLE project_working_copies(id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE, data TEXT NOT NULL);
CREATE INDEX project_working_copies_project ON project_working_copies(project_id);
CREATE TABLE worktrees(
  id TEXT PRIMARY KEY, agent_id TEXT NOT NULL REFERENCES agents(id),
  source TEXT NOT NULL, path TEXT NOT NULL, data TEXT NOT NULL,
  UNIQUE(agent_id,source,path)
);
CREATE TABLE project_worktrees(
  id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  source TEXT NOT NULL, path TEXT NOT NULL, data TEXT NOT NULL,
  UNIQUE(project_id,source,path)
);
CREATE TABLE providers(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE provider_catalogs(
  provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
  config_dir TEXT NOT NULL, cwd TEXT NOT NULL, data TEXT NOT NULL,
  updated_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(provider_id,config_dir,cwd)
);
CREATE TABLE plugins(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE chats(
  id TEXT PRIMARY KEY,
  agent_id TEXT NOT NULL REFERENCES agents(id),
  data TEXT NOT NULL,
  title_run_id TEXT
);
CREATE UNIQUE INDEX chat_task ON chats(json_extract(data,'$.taskId')) WHERE json_type(data,'$.taskId') = 'text';
CREATE UNIQUE INDEX note_chat ON chats(agent_id,json_extract(data,'$.noteId')) WHERE json_type(data,'$.noteId')='text';
CREATE UNIQUE INDEX task_source_chat ON chats(agent_id,json_extract(data,'$.taskSourceId')) WHERE json_type(data,'$.taskSourceId')='text';
CREATE UNIQUE INDEX work_item_chat ON chats(agent_id) WHERE json_extract(data,'$.source')='workItem';
CREATE UNIQUE INDEX works_chat ON chats(agent_id) WHERE json_extract(data,'$.source')='works';
CREATE UNIQUE INDEX delegation_group_chat ON chats(agent_id,json_extract(data,'$.delegationGroup'),COALESCE(json_extract(data,'$.sharedScope.hubId'),''),COALESCE(json_extract(data,'$.sharedScope.spaceId'),'')) WHERE json_type(data,'$.delegationGroup')='text' AND json_extract(data,'$.delegationGroup')<>'';
CREATE INDEX chat_title_runs ON chats(title_run_id) WHERE title_run_id IS NOT NULL;
CREATE TABLE note_handovers(
  note_id TEXT PRIMARY KEY,
  agent_id TEXT REFERENCES agents(id) ON DELETE CASCADE,
  chat_id TEXT REFERENCES chats(id) ON DELETE SET NULL,
  one_click INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE task_views(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE task_sources(
  id TEXT PRIMARY KEY,
  plugin_id TEXT NOT NULL REFERENCES plugins(id),
  contribution_id TEXT NOT NULL,
  target_id TEXT NOT NULL,
  name TEXT NOT NULL,
  project_id TEXT NOT NULL DEFAULT '',
  summary TEXT NOT NULL DEFAULT '',
  ` + taskSourceSyncKindColumn + `,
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
CREATE TABLE sessions(
  id TEXT PRIMARY KEY,
  chat_id TEXT NOT NULL REFERENCES chats(id),
  kind TEXT NOT NULL CHECK(kind IN ('main','topic')),
  data TEXT NOT NULL,
  title_run_id TEXT,
  activity TEXT
);
CREATE INDEX sessions_chat ON sessions(chat_id);
CREATE UNIQUE INDEX one_main ON sessions(chat_id) WHERE kind='main';
CREATE INDEX chat_topics ON sessions(chat_id) WHERE kind='topic';
CREATE UNIQUE INDEX topic_task ON sessions(json_extract(data,'$.taskId'))
  WHERE kind='topic' AND json_type(data,'$.taskId')='text';
CREATE UNIQUE INDEX one_topic_per_source ON sessions(json_extract(data,'$.sourceRunId'))
  WHERE kind='topic' AND json_extract(data,'$.sourceRunId') IS NOT NULL;
CREATE TABLE runs(
  sequence INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  session_id TEXT NOT NULL REFERENCES sessions(id),
  chat_id TEXT NOT NULL REFERENCES chats(id),
  agent_id TEXT NOT NULL REFERENCES agents(id),
  command_id TEXT NOT NULL UNIQUE,
  input_hash TEXT NOT NULL,
  status TEXT NOT NULL,
  data TEXT NOT NULL,
  position INTEGER GENERATED ALWAYS AS (
    CASE WHEN json_extract(data,'$.superseded') THEN NULL
    ELSE COALESCE(NULLIF(json_extract(data,'$.sequence'),0),sequence) END
  ) VIRTUAL
);
CREATE TABLE run_turn_diffs(run_id TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE, patch TEXT NOT NULL);
CREATE INDEX session_runs ON runs(session_id, sequence);
CREATE INDEX chat_runs ON runs(chat_id, sequence);
CREATE INDEX session_run_positions ON runs(session_id, position);
CREATE UNIQUE INDEX chat_run_positions ON runs(chat_id, position);
CREATE INDEX agent_run_positions ON runs(agent_id, position);
CREATE INDEX comparison_runs ON runs(session_id, sequence) WHERE json_type(data,'$.comparisonId') = 'text';
CREATE INDEX active_runs ON runs(sequence)
  WHERE status IN ('starting','running','waiting_user','cancelling','unknown','queued');
CREATE UNIQUE INDEX paused_runs ON runs(session_id) WHERE status='paused';
CREATE INDEX runs_status_finished ON runs(status,coalesce(json_extract(data,'$.finishedAt'),''));
` + worksIssuesDDL + `
CREATE INDEX issues_status ON issues(status) WHERE deleted=0;
CREATE INDEX issues_due ON issues(due_at) WHERE due_at>0 AND deleted=0;
CREATE TABLE comparisons(id TEXT PRIMARY KEY, chat_id TEXT NOT NULL REFERENCES chats(id), position INTEGER NOT NULL, command_id TEXT NOT NULL UNIQUE, input_hash TEXT NOT NULL, data TEXT NOT NULL, UNIQUE(chat_id,position));
CREATE TABLE run_dependencies(
  run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  after_run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  PRIMARY KEY(run_id, after_run_id)
);
CREATE INDEX run_dependencies_after ON run_dependencies(after_run_id);
CREATE TABLE automations(
  id TEXT PRIMARY KEY, data TEXT NOT NULL,
  state TEXT NOT NULL CHECK(state IN ('active','paused','archived')),
  next_at INTEGER, event_token TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '',
  bound_chat_id TEXT REFERENCES chats(id),
  bound_chats TEXT NOT NULL DEFAULT '{}',
  bound_session_id TEXT,
  bound_sessions TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX automation_due ON automations(next_at) WHERE state='active';
CREATE TABLE automation_runs(
  id TEXT PRIMARY KEY, automation_id TEXT NOT NULL REFERENCES automations(id), name TEXT NOT NULL,
  trigger TEXT NOT NULL CHECK(trigger IN ('schedule','event','manual')),
  planned_at INTEGER, created_at TEXT NOT NULL, event_count INTEGER NOT NULL DEFAULT 0,
  run_id TEXT UNIQUE REFERENCES runs(id) ON DELETE SET NULL,
  status TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '', done INTEGER NOT NULL DEFAULT 0,
  work_item INTEGER NOT NULL DEFAULT 1,
  target_id TEXT NOT NULL DEFAULT '',
  agent_id TEXT NOT NULL DEFAULT '',
  event_payload TEXT NOT NULL DEFAULT '',
  snoozed_until INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX automation_history ON automation_runs(automation_id);
CREATE UNIQUE INDEX automation_slot_target ON automation_runs(automation_id, target_id, planned_at)
  WHERE trigger='schedule';
CREATE TABLE automation_events(
  id INTEGER PRIMARY KEY, automation_id TEXT NOT NULL REFERENCES automations(id),
  event_key TEXT, payload TEXT, UNIQUE(automation_id, event_key)
);
CREATE INDEX automation_pending_events ON automation_events(automation_id, id)
  WHERE payload IS NOT NULL;
CREATE TABLE automation_event_sources(
  automation_id TEXT PRIMARY KEY REFERENCES automations(id),
  secret_id TEXT NOT NULL DEFAULT '', secret_fields TEXT NOT NULL DEFAULT '[]',
  cursor TEXT NOT NULL DEFAULT '', poll_at INTEGER NOT NULL DEFAULT 0,
  error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE channel_connections(kind TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE channel_deliveries(
  run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  binding_id TEXT NOT NULL, message_id TEXT NOT NULL,
  part TEXT NOT NULL CHECK(part IN ('answer','request')),
  status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','sending','sent','failed','unknown','cancelled')),
  attempts INTEGER NOT NULL DEFAULT 0,
  next_retry_at INTEGER NOT NULL DEFAULT 0,
  context_ready INTEGER NOT NULL DEFAULT 1,
  PRIMARY KEY(run_id, part)
);
CREATE INDEX pending_channel_deliveries ON channel_deliveries(binding_id, part) WHERE status='pending';
CREATE TABLE feishu_delivery_meta(
  run_id TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
  data TEXT NOT NULL
);
CREATE TABLE personal_channel_turns(
  run_id TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE, binding TEXT NOT NULL, chat TEXT NOT NULL,
  conversation TEXT NOT NULL, thread TEXT NOT NULL, command TEXT NOT NULL, signature TEXT NOT NULL,
  answer_id TEXT NOT NULL DEFAULT '', context_ready INTEGER NOT NULL,
  reaction TEXT NOT NULL DEFAULT '', reaction_status TEXT NOT NULL DEFAULT '',
  chat_name TEXT NOT NULL DEFAULT '',
  reply_mode TEXT NOT NULL DEFAULT ''
);
CREATE INDEX personal_channel_conversation ON personal_channel_turns(binding,chat,conversation);
CREATE INDEX personal_channel_answer ON personal_channel_turns(binding,chat,answer_id) WHERE answer_id<>'';
CREATE TABLE personal_channel_chats(
  binding TEXT NOT NULL,
  agent_id TEXT NOT NULL REFERENCES agents(id),
  scope TEXT NOT NULL,
  chat_id TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
  PRIMARY KEY(binding, agent_id, scope)
);
CREATE TABLE attachments(id TEXT PRIMARY KEY, chat_id TEXT NOT NULL REFERENCES chats(id), data TEXT NOT NULL);
CREATE TABLE draft_attachments(id TEXT PRIMARY KEY, agent_id TEXT NOT NULL REFERENCES agents(id), data TEXT NOT NULL);
CREATE TABLE run_attachments(run_id TEXT NOT NULL REFERENCES runs(id), attachment_id TEXT NOT NULL REFERENCES attachments(id), PRIMARY KEY(run_id, attachment_id));
CREATE TABLE requests(id TEXT PRIMARY KEY, run_id TEXT NOT NULL REFERENCES runs(id), chat_id TEXT NOT NULL REFERENCES chats(id), status TEXT NOT NULL, data TEXT NOT NULL);
CREATE INDEX requests_run_status ON requests(run_id,status);
CREATE INDEX requests_pending_chat ON requests(chat_id) WHERE status='pending';
CREATE TABLE delegations(id TEXT PRIMARY KEY, parent_run_id TEXT NOT NULL REFERENCES runs(id), request_key TEXT NOT NULL, input_hash TEXT NOT NULL, data TEXT NOT NULL, UNIQUE(parent_run_id, request_key));
CREATE TABLE delegation_runs(
  id TEXT PRIMARY KEY,
  delegation_id TEXT NOT NULL REFERENCES delegations(id) ON DELETE CASCADE,
  parent_session_id TEXT NOT NULL,
  parent_run_id TEXT NOT NULL REFERENCES runs(id),
  child_run_id TEXT NOT NULL UNIQUE REFERENCES runs(id),
  request_key TEXT NOT NULL,
  input_hash TEXT NOT NULL,
  turn INTEGER NOT NULL,
  auto_wake INTEGER NOT NULL DEFAULT 1,
  receipt_consumed INTEGER NOT NULL DEFAULT 0,
  wake_run_id TEXT NOT NULL DEFAULT '',
  child_read_by_user INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  UNIQUE(parent_run_id, request_key)
);
CREATE INDEX delegation_runs_parent_session ON delegation_runs(parent_session_id, created_at);
CREATE INDEX delegation_runs_delegation ON delegation_runs(delegation_id, turn);
CREATE INDEX delegation_runs_wake_run ON delegation_runs(wake_run_id) WHERE wake_run_id<>'';
CREATE TABLE events(sequence INTEGER PRIMARY KEY AUTOINCREMENT, data TEXT NOT NULL);
`

const legacyCoreSchemaDDL = `
CREATE TABLE IF NOT EXISTS settings(key TEXT PRIMARY KEY, value TEXT NOT NULL);
INSERT OR IGNORE INTO settings(key,value) SELECT '` + StarterAgentPending + `','1'
WHERE NOT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='agents');
INSERT OR IGNORE INTO settings(key,value) SELECT '` + PermissionSetupPending + `','1'
WHERE NOT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='agents');
CREATE TABLE IF NOT EXISTS agents(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS projects(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS skill_directories(path TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS removed_skill_directories(path TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS skill_subscriptions(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS working_copies(id TEXT PRIMARY KEY, agent_id TEXT NOT NULL REFERENCES agents(id), data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS agent_working_copies ON working_copies(agent_id);
CREATE TABLE IF NOT EXISTS project_working_copies(id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS project_working_copies_project ON project_working_copies(project_id);
CREATE TABLE IF NOT EXISTS worktrees(
  id TEXT PRIMARY KEY, agent_id TEXT NOT NULL REFERENCES agents(id),
  source TEXT NOT NULL, path TEXT NOT NULL, data TEXT NOT NULL,
  UNIQUE(agent_id,source,path)
);
CREATE TABLE IF NOT EXISTS project_worktrees(
  id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  source TEXT NOT NULL, path TEXT NOT NULL, data TEXT NOT NULL,
  UNIQUE(project_id,source,path)
);
CREATE TABLE IF NOT EXISTS providers(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS provider_catalogs(
  provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
  config_dir TEXT NOT NULL, cwd TEXT NOT NULL, data TEXT NOT NULL,
  updated_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(provider_id,config_dir,cwd)
);
CREATE TABLE IF NOT EXISTS plugins(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS chats(id TEXT PRIMARY KEY, agent_id TEXT NOT NULL REFERENCES agents(id), data TEXT NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS chat_task ON chats(json_extract(data,'$.taskId')) WHERE json_type(data,'$.taskId') = 'text';
CREATE UNIQUE INDEX IF NOT EXISTS note_chat ON chats(agent_id,json_extract(data,'$.noteId')) WHERE json_type(data,'$.noteId')='text';
CREATE UNIQUE INDEX IF NOT EXISTS task_source_chat ON chats(agent_id,json_extract(data,'$.taskSourceId')) WHERE json_type(data,'$.taskSourceId')='text';
CREATE UNIQUE INDEX IF NOT EXISTS work_item_chat ON chats(agent_id) WHERE json_extract(data,'$.source')='workItem';
CREATE UNIQUE INDEX IF NOT EXISTS works_chat ON chats(agent_id) WHERE json_extract(data,'$.source')='works';
CREATE UNIQUE INDEX IF NOT EXISTS delegation_group_chat ON chats(agent_id,json_extract(data,'$.delegationGroup'),COALESCE(json_extract(data,'$.sharedScope.hubId'),''),COALESCE(json_extract(data,'$.sharedScope.spaceId'),'')) WHERE json_type(data,'$.delegationGroup')='text' AND json_extract(data,'$.delegationGroup')<>'';
CREATE TABLE IF NOT EXISTS note_handovers(
  note_id TEXT PRIMARY KEY, agent_id TEXT REFERENCES agents(id) ON DELETE CASCADE, chat_id TEXT REFERENCES chats(id) ON DELETE SET NULL
);
CREATE TABLE IF NOT EXISTS task_views(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS task_sources(
  id TEXT PRIMARY KEY, plugin_id TEXT NOT NULL REFERENCES plugins(id), contribution_id TEXT NOT NULL,
  target_id TEXT NOT NULL, name TEXT NOT NULL, ` + taskSourceSyncKindColumn + `,
  status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active','paused','removed')),
  cursor TEXT NOT NULL DEFAULT '', last_synced_at INTEGER NOT NULL DEFAULT 0,
  next_sync_at INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '',
  UNIQUE(plugin_id, contribution_id, target_id)
);
CREATE TABLE IF NOT EXISTS sessions(id TEXT PRIMARY KEY, chat_id TEXT NOT NULL REFERENCES chats(id), kind TEXT NOT NULL CHECK(kind IN ('main','topic')), data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS sessions_chat ON sessions(chat_id);
CREATE UNIQUE INDEX IF NOT EXISTS one_main ON sessions(chat_id) WHERE kind='main';
CREATE INDEX IF NOT EXISTS chat_topics ON sessions(chat_id) WHERE kind='topic';
CREATE UNIQUE INDEX IF NOT EXISTS topic_task ON sessions(json_extract(data,'$.taskId'))
WHERE kind='topic' AND json_type(data,'$.taskId')='text';
CREATE UNIQUE INDEX IF NOT EXISTS one_topic_per_source ON sessions(json_extract(data,'$.sourceRunId'))
WHERE kind='topic' AND json_extract(data,'$.sourceRunId') IS NOT NULL;
CREATE TABLE IF NOT EXISTS runs(sequence INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE, session_id TEXT NOT NULL REFERENCES sessions(id), chat_id TEXT NOT NULL REFERENCES chats(id), agent_id TEXT NOT NULL REFERENCES agents(id), command_id TEXT NOT NULL UNIQUE, input_hash TEXT NOT NULL, status TEXT NOT NULL, data TEXT NOT NULL);
DROP TABLE IF EXISTS runtime_events;
DROP TABLE IF EXISTS runtime_commands;
DROP TABLE IF EXISTS runtime_hosts;
CREATE TABLE IF NOT EXISTS run_turn_diffs(run_id TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE, patch TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS session_runs ON runs(session_id, sequence);
CREATE INDEX IF NOT EXISTS chat_runs ON runs(chat_id, sequence);
` + worksIssuesDDL + `
CREATE TABLE IF NOT EXISTS comparisons(id TEXT PRIMARY KEY, chat_id TEXT NOT NULL REFERENCES chats(id), position INTEGER NOT NULL, command_id TEXT NOT NULL UNIQUE, input_hash TEXT NOT NULL, data TEXT NOT NULL, UNIQUE(chat_id,position));
CREATE TABLE IF NOT EXISTS run_dependencies(
  run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  after_run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  PRIMARY KEY(run_id, after_run_id)
);
CREATE INDEX IF NOT EXISTS run_dependencies_after ON run_dependencies(after_run_id);
CREATE INDEX IF NOT EXISTS active_runs ON runs(sequence)
  WHERE status IN ('starting','running','waiting_user','cancelling','unknown','queued');
CREATE UNIQUE INDEX IF NOT EXISTS paused_runs ON runs(session_id) WHERE status='paused';
CREATE TABLE IF NOT EXISTS automations(
  id TEXT PRIMARY KEY, data TEXT NOT NULL,
  state TEXT NOT NULL CHECK(state IN ('active','paused','archived')),
  next_at INTEGER, event_token TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '',
  bound_chat_id TEXT REFERENCES chats(id),
  bound_chats TEXT NOT NULL DEFAULT '{}',
  bound_session_id TEXT,
  bound_sessions TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS automation_due ON automations(next_at) WHERE state='active';
CREATE TABLE IF NOT EXISTS automation_runs(
  id TEXT PRIMARY KEY, automation_id TEXT NOT NULL REFERENCES automations(id), name TEXT NOT NULL,
  trigger TEXT NOT NULL CHECK(trigger IN ('schedule','event','manual')),
  planned_at INTEGER, created_at TEXT NOT NULL, event_count INTEGER NOT NULL DEFAULT 0,
  run_id TEXT UNIQUE REFERENCES runs(id) ON DELETE SET NULL,
  status TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '', done INTEGER NOT NULL DEFAULT 0,
  work_item INTEGER NOT NULL DEFAULT 1,
  target_id TEXT NOT NULL DEFAULT '',
  agent_id TEXT NOT NULL DEFAULT '',
  event_payload TEXT NOT NULL DEFAULT '',
  snoozed_until INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS automation_history ON automation_runs(automation_id);
CREATE TABLE IF NOT EXISTS automation_events(
  id INTEGER PRIMARY KEY, automation_id TEXT NOT NULL REFERENCES automations(id),
  event_key TEXT, payload TEXT, UNIQUE(automation_id, event_key)
);
CREATE INDEX IF NOT EXISTS automation_pending_events ON automation_events(automation_id, id)
  WHERE payload IS NOT NULL;
CREATE TABLE IF NOT EXISTS automation_event_sources(
  automation_id TEXT PRIMARY KEY REFERENCES automations(id),
  secret_id TEXT NOT NULL DEFAULT '', secret_fields TEXT NOT NULL DEFAULT '[]',
  cursor TEXT NOT NULL DEFAULT '', poll_at INTEGER NOT NULL DEFAULT 0,
  error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS channel_connections(
  kind TEXT PRIMARY KEY, data TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS channel_deliveries(
  run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  binding_id TEXT NOT NULL, message_id TEXT NOT NULL,
  part TEXT NOT NULL CHECK(part IN ('answer','request')),
  status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','sending','sent','failed','unknown','cancelled')),
  attempts INTEGER NOT NULL DEFAULT 0,
  next_retry_at INTEGER NOT NULL DEFAULT 0,
  context_ready INTEGER NOT NULL DEFAULT 1,
  PRIMARY KEY(run_id, part)
);
CREATE INDEX IF NOT EXISTS pending_channel_deliveries ON channel_deliveries(binding_id, part) WHERE status='pending';
CREATE TABLE IF NOT EXISTS feishu_delivery_meta(
  run_id TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
  data TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS personal_channel_turns(
  run_id TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE, binding TEXT NOT NULL, chat TEXT NOT NULL,
  conversation TEXT NOT NULL, thread TEXT NOT NULL, command TEXT NOT NULL, signature TEXT NOT NULL,
  answer_id TEXT NOT NULL DEFAULT '', context_ready INTEGER NOT NULL,
  reaction TEXT NOT NULL DEFAULT '', reaction_status TEXT NOT NULL DEFAULT '',
  chat_name TEXT NOT NULL DEFAULT '',
  reply_mode TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS personal_channel_conversation ON personal_channel_turns(binding,chat,conversation);
CREATE INDEX IF NOT EXISTS personal_channel_answer ON personal_channel_turns(binding,chat,answer_id) WHERE answer_id<>'';
CREATE TABLE IF NOT EXISTS personal_channel_chats(
  binding TEXT NOT NULL,
  agent_id TEXT NOT NULL REFERENCES agents(id),
  scope TEXT NOT NULL,
  chat_id TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
  PRIMARY KEY(binding, agent_id, scope)
);
CREATE TABLE IF NOT EXISTS attachments(id TEXT PRIMARY KEY, chat_id TEXT NOT NULL REFERENCES chats(id), data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS draft_attachments(id TEXT PRIMARY KEY, agent_id TEXT NOT NULL REFERENCES agents(id), data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS run_attachments(run_id TEXT NOT NULL REFERENCES runs(id), attachment_id TEXT NOT NULL REFERENCES attachments(id), PRIMARY KEY(run_id, attachment_id));
CREATE TABLE IF NOT EXISTS requests(id TEXT PRIMARY KEY, run_id TEXT NOT NULL REFERENCES runs(id), chat_id TEXT NOT NULL REFERENCES chats(id), status TEXT NOT NULL, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS requests_run_status ON requests(run_id,status);
CREATE INDEX IF NOT EXISTS requests_pending_chat ON requests(chat_id) WHERE status='pending';
CREATE INDEX IF NOT EXISTS runs_status_finished ON runs(status,coalesce(json_extract(data,'$.finishedAt'),''));
CREATE TABLE IF NOT EXISTS delegations(id TEXT PRIMARY KEY, parent_run_id TEXT NOT NULL REFERENCES runs(id), request_key TEXT NOT NULL, input_hash TEXT NOT NULL, data TEXT NOT NULL, UNIQUE(parent_run_id, request_key));
CREATE TABLE IF NOT EXISTS delegation_runs(
  id TEXT PRIMARY KEY,
  delegation_id TEXT NOT NULL REFERENCES delegations(id) ON DELETE CASCADE,
  parent_session_id TEXT NOT NULL,
  parent_run_id TEXT NOT NULL REFERENCES runs(id),
  child_run_id TEXT NOT NULL UNIQUE REFERENCES runs(id),
  request_key TEXT NOT NULL,
  input_hash TEXT NOT NULL,
  turn INTEGER NOT NULL,
  auto_wake INTEGER NOT NULL DEFAULT 1,
  receipt_consumed INTEGER NOT NULL DEFAULT 0,
  wake_run_id TEXT NOT NULL DEFAULT '',
  child_read_by_user INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  UNIQUE(parent_run_id, request_key)
);
CREATE INDEX IF NOT EXISTS delegation_runs_parent_session ON delegation_runs(parent_session_id, created_at);
CREATE INDEX IF NOT EXISTS delegation_runs_delegation ON delegation_runs(delegation_id, turn);
CREATE INDEX IF NOT EXISTS delegation_runs_wake_run ON delegation_runs(wake_run_id) WHERE wake_run_id<>'';
CREATE TABLE IF NOT EXISTS events(sequence INTEGER PRIMARY KEY AUTOINCREMENT, data TEXT NOT NULL);
UPDATE agents SET data = CASE
  WHEN json_extract(data, '$.avatar') = '' THEN json_remove(data, '$.avatar')
  ELSE json_set(data, '$.avatar', json_object('kind', 'emoji', 'value', json_extract(data, '$.avatar')))
END WHERE json_type(data, '$.avatar') = 'text';
UPDATE sessions SET data = json_remove(json_set(data,
  '$.roots', json_extract(data, '$.profile.roots'),
  '$.primaryRootId', json_extract(data, '$.profile.primaryRootId'),
  '$.selection', CASE WHEN COALESCE(json_extract(data, '$.selection.provider'), '') = ''
    THEN json_object(
      'provider', json_extract(data, '$.profile.provider'),
      'model', json_extract(data, '$.profile.model'),
      'permission', json_extract(data, '$.profile.permission'),
      'effort', '', 'fast', json('false'))
    ELSE json_set(json_extract(data, '$.selection'), '$.permission', COALESCE(
      NULLIF(json_extract(data, '$.selection.permission'), ''),
      CASE WHEN json_extract(data, '$.selection.provider') = json_extract(data, '$.profile.provider')
        THEN json_extract(data, '$.profile.permission') ELSE 'ask' END))
    END), '$.profile', '$.revision')
WHERE json_type(data, '$.profile') = 'object';
UPDATE agents SET data = json_remove(data, '$.revision') WHERE json_type(data, '$.revision') IS NOT NULL;
`
