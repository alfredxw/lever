package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lever/internal/sqlitedb"
)

func TestStoreSchemaVersionUpgradeAndDowngradeGuard(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var ver int
	if err := s.DB.QueryRow("PRAGMA user_version").Scan(&ver); err != nil || ver != CurrentSchemaVersion {
		t.Fatalf("fresh user_version = %d (%v), want %d", ver, err, CurrentSchemaVersion)
	}

	// Simulate a version 6 database with legacy peer_clock and without
	// provider_catalogs.updated_at or tables added after the v6 stamp.
	if _, err := s.DB.Exec(`
CREATE TABLE peer_clock(hub TEXT, space TEXT, seq INTEGER);
DROP TABLE run_tool_outputs;
DROP TABLE provider_usage;
DELETE FROM settings WHERE key = '` + toolOutputsExtractedFlag + `';
DROP TABLE provider_catalogs;
CREATE TABLE provider_catalogs(
  provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
  config_dir TEXT NOT NULL, cwd TEXT NOT NULL, data TEXT NOT NULL,
  PRIMARY KEY(provider_id,config_dir,cwd)
);
DELETE FROM schema_migrations;
PRAGMA user_version=6;`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	var steps []sqlitedb.MigrationProgress
	upgraded, err := OpenWithOptions(dir, OpenOptions{
		OnMigrationProgress: func(p sqlitedb.MigrationProgress) { steps = append(steps, p) },
	})
	if err != nil {
		t.Fatalf("upgrade from v6: %v", err)
	}
	if len(steps) != CurrentSchemaVersion-6 || steps[len(steps)-1].Version != CurrentSchemaVersion {
		t.Fatalf("unexpected migration progress: %+v", steps)
	}
	if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf("lever.db.pre-v%d.bak", CurrentSchemaVersion))); err != nil {
		t.Fatalf("expected pre-migration backup snapshot: %v", err)
	}
	if hasPeerClock, err := TableExists(upgraded.DB, "peer_clock"); err != nil || hasPeerClock {
		t.Fatalf("expected peer_clock dropped: exists=%v err=%v", hasPeerClock, err)
	}
	for _, table := range []string{"run_tool_outputs", "provider_usage", "run_change_diffs"} {
		if exists, err := TableExists(upgraded.DB, table); err != nil || !exists {
			t.Fatalf("expected %s created: exists=%v err=%v", table, exists, err)
		}
	}
	var hasUpdatedAt bool
	if err := upgraded.DB.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('provider_catalogs') WHERE name='updated_at')").Scan(&hasUpdatedAt); err != nil || !hasUpdatedAt {
		t.Fatalf("expected provider_catalogs.updated_at column: exists=%v err=%v", hasUpdatedAt, err)
	}
	var hasNotifyAlerts bool
	if err := upgraded.DB.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('remote_push_devices') WHERE name='notify_alerts')").Scan(&hasNotifyAlerts); err != nil || !hasNotifyAlerts {
		t.Fatalf("expected remote_push_devices.notify_alerts column: exists=%v err=%v", hasNotifyAlerts, err)
	}

	// Simulate an existing v8 database whose remote_push_devices predates notify_alerts.
	if _, err := upgraded.DB.Exec(`
DROP TABLE remote_push_outbox;
DROP TABLE remote_push_devices;
CREATE TABLE remote_push_devices(hub TEXT NOT NULL,space TEXT NOT NULL,controller TEXT NOT NULL,platform TEXT NOT NULL DEFAULT 'ios',token TEXT NOT NULL,apns_env TEXT NOT NULL DEFAULT '',locale TEXT NOT NULL DEFAULT '',seal_key BLOB NOT NULL,silence_when_desktop_active INTEGER NOT NULL DEFAULT 1,notify_requests INTEGER NOT NULL DEFAULT 1,notify_results INTEGER NOT NULL DEFAULT 1,notify_failures INTEGER NOT NULL DEFAULT 1,PRIMARY KEY(hub,space,controller),FOREIGN KEY(hub,space,controller) REFERENCES remote_trusted_controllers(hub,space,controller) ON DELETE CASCADE);
CREATE TABLE remote_push_outbox(id INTEGER PRIMARY KEY AUTOINCREMENT,hub TEXT NOT NULL,space TEXT NOT NULL,controller TEXT NOT NULL,kind TEXT NOT NULL,object TEXT NOT NULL,status TEXT NOT NULL,due INTEGER NOT NULL,expires INTEGER NOT NULL,attempts INTEGER NOT NULL DEFAULT 0,UNIQUE(hub,space,controller,kind,object),FOREIGN KEY(hub,space,controller) REFERENCES remote_push_devices(hub,space,controller) ON DELETE CASCADE);
DELETE FROM schema_migrations WHERE version >= 9;
PRAGMA user_version=8;`); err != nil {
		t.Fatal(err)
	}
	if err := upgraded.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err = Open(dir)
	if err != nil {
		t.Fatalf("upgrade from v8: %v", err)
	}
	hasNotifyAlerts = false
	if err := upgraded.DB.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('remote_push_devices') WHERE name='notify_alerts')").Scan(&hasNotifyAlerts); err != nil || !hasNotifyAlerts {
		t.Fatalf("expected v8->v9 migration to add remote_push_devices.notify_alerts: exists=%v err=%v", hasNotifyAlerts, err)
	}

	// Simulate downgrade: bump schema version above binary support and verify fail-closed.
	if _, err := upgraded.DB.Exec("PRAGMA user_version=99"); err != nil {
		t.Fatal(err)
	}
	if err := upgraded.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); !errors.Is(err, sqlitedb.ErrSchemaTooNew) {
		t.Fatalf("expected ErrSchemaTooNew on future DB, got %v", err)
	}
}

func TestUpgradeV9PreservesDirectController(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`
ALTER TABLE remote_trusted_controllers DROP COLUMN cloud_account_id;
ALTER TABLE remote_trusted_controllers DROP COLUMN expires_at;
INSERT INTO remote_memberships(hub,space,origin,credential,epoch) VALUES('mac','mac','','','');
INSERT INTO remote_trusted_controllers(hub,space,controller,pub,name) VALUES('mac','mac','phone',x'1234','iPhone');
DELETE FROM schema_migrations WHERE version >= 10;
PRAGMA user_version=9;`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	var trusted bool
	err = upgraded.DB.QueryRow(`SELECT EXISTS(SELECT 1 FROM remote_trusted_controllers
		WHERE hub='mac' AND space='mac' AND controller='phone' AND pub=x'1234'
		AND name='iPhone' AND cloud_account_id='' AND expires_at=0)`).Scan(&trusted)
	if err != nil || !trusted {
		t.Fatalf("direct pairing lost after v9 upgrade: trusted=%v err=%v", trusted, err)
	}
}

func TestAutomationEventDeliveryMigration(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`
DROP TABLE automation_event_deliveries;
DELETE FROM schema_migrations WHERE version>=11;
PRAGMA user_version=10;
INSERT INTO automations(id,data,state) VALUES
 ('partial','{"trigger":{"kind":"event","batchSize":1},"targets":[{"id":"a"},{"id":"b"}]}','active'),
 ('new','{"trigger":{"kind":"event","batchSize":1},"targets":[{"id":"a"},{"id":"b"}]}','active'),
 ('single','{"trigger":{"kind":"event","batchSize":1}}','active');
INSERT INTO automation_events(automation_id,payload)
 SELECT id, CASE WHEN id='new' THEN '{"id":2}' ELSE '{"id":1}' END FROM automations;
INSERT INTO automation_runs(id,automation_id,name,trigger,created_at,target_id,event_payload)
 SELECT id,id,'review','event','2026-12-15','a','[{"id":1}]' FROM automations;
`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var ok bool
	if err := s.DB.QueryRow(`SELECT
 (SELECT count(*) FROM automations WHERE state='active')=2 AND
 EXISTS(SELECT 1 FROM automations WHERE id='partial' AND state='paused' AND error<>'') AND
 (SELECT count(*) FROM automation_events WHERE payload IS NOT NULL)=3 AND
 NOT EXISTS(SELECT 1 FROM automation_event_deliveries)`).Scan(&ok); err != nil || !ok {
		t.Fatalf("upgrade must preserve inboxes and pause only ambiguous legacy deliveries: ok=%v err=%v", ok, err)
	}
}

func TestSSHSharingUpgradePreservesPrivatePeer(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.DB.Exec(`
DROP TABLE remote_ssh_shares;
INSERT INTO remote_peers VALUES ('devbox','{}','grant','ssh://devbox','Devbox','linux');
INSERT INTO remote_ssh_peers(node_id,ssh_host) VALUES ('devbox','remote');
DELETE FROM schema_migrations WHERE version>=12;
PRAGMA user_version=11;`)
	s.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var host string
	if err = s.DB.QueryRow("SELECT ssh_host FROM remote_ssh_peers LEFT JOIN remote_ssh_shares USING(node_id) WHERE node_id='devbox' AND account_id IS NULL").Scan(&host); err != nil || host != "remote" {
		t.Fatalf("private SSH peer after upgrade: %q %v", host, err)
	}
}

func TestUpgradeV18AddsAutomationBoundSessions(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`
ALTER TABLE automations DROP COLUMN bound_session_id;
ALTER TABLE automations DROP COLUMN bound_sessions;
INSERT INTO automations(id,data,state,bound_chats) VALUES('auto-1','{"name":"Legacy"}','active','{"t1":"c1"}');
DELETE FROM schema_migrations WHERE version >= 19;
PRAGMA user_version=18;`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := Open(dir)
	if err != nil {
		t.Fatalf("upgrade from v18 without bound_session columns: %v", err)
	}
	var ver int
	if err := upgraded.DB.QueryRow("PRAGMA user_version").Scan(&ver); err != nil || ver != CurrentSchemaVersion {
		upgraded.Close()
		t.Fatalf("user_version after v18 upgrade = %d (%v), want %d", ver, err, CurrentSchemaVersion)
	}
	var boundSessionID *string
	var boundSessions string
	if err := upgraded.DB.QueryRow(`SELECT a.bound_session_id, a.bound_sessions FROM automations a WHERE a.id='auto-1'`).Scan(&boundSessionID, &boundSessions); err != nil {
		upgraded.Close()
		t.Fatalf("query automations bound_session columns after upgrade: %v", err)
	}
	if boundSessionID != nil || boundSessions != "{}" {
		upgraded.Close()
		t.Fatalf("upgraded defaults = (%v, %q), want (nil, {})", boundSessionID, boundSessions)
	}

	// Re-run v18 -> v19 when both columns already exist (e.g. fresh DB initialized at v18
	// after bound_session_id was added to freshStoreDDL) and confirm values are preserved.
	if _, err := upgraded.DB.Exec(`
UPDATE automations SET bound_session_id='sess-1', bound_sessions='{"t1":"sess-1"}' WHERE id='auto-1';
DELETE FROM schema_migrations WHERE version >= 19;
PRAGMA user_version=18;`); err != nil {
		upgraded.Close()
		t.Fatal(err)
	}
	if err := upgraded.Close(); err != nil {
		t.Fatal(err)
	}

	reupgraded, err := Open(dir)
	if err != nil {
		t.Fatalf("idempotent v18 -> v19 upgrade failed: %v", err)
	}
	defer reupgraded.Close()
	var keptSessionID string
	var keptSessions string
	if err := reupgraded.DB.QueryRow(`SELECT a.bound_session_id, a.bound_sessions FROM automations a WHERE a.id='auto-1'`).Scan(&keptSessionID, &keptSessions); err != nil {
		t.Fatalf("query automations after idempotent upgrade: %v", err)
	}
	if keptSessionID != "sess-1" || keptSessions != `{"t1":"sess-1"}` {
		t.Fatalf("preserved values = (%q, %q), want (sess-1, {\"t1\":\"sess-1\"})", keptSessionID, keptSessions)
	}
}

func TestUpgradeV19ConvergesLegacyTopicsToCanonicalMainChat(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()
	if _, err := s.DB.ExecContext(ctx, `
INSERT INTO agents(id,data) VALUES
  ('ag-1','{"id":"ag-1","name":"denova"}'),
  ('ag-auto-only','{"id":"ag-auto-only","name":"Notes"}');

-- ag-1 chats:
--   c-main: canonical user chat with foreground main session
--   c-user-extra: newer user chat with only topics (no main)
--   c-user-empty: empty placeholder user chat
--   c-auto: legacy dedicated automation chat (only topics)
--   c-works: legacy works chat (only topics)
--   c-feishu: legacy feishu channel chat (topic missing session.channel)
--   c-legacy-main: legacy chat with a main session + sourceRunId topic + handoff topic from main
--   c-shared: sharedScope delegation chat (must stay isolated)
--   c-local: localOnly chat (must stay isolated)
INSERT INTO chats(id,agent_id,data) VALUES
  ('c-main','ag-1','{"id":"c-main","agentId":"ag-1","title":"say hi","source":"user","createdAt":"2026-11-01T00:00:00Z","updatedAt":"2026-11-18T00:00:00Z"}'),
  ('c-user-extra','ag-1','{"id":"c-user-extra","agentId":"ag-1","title":"extra user","source":"user","createdAt":"2026-12-01T00:00:00Z","updatedAt":"2026-12-15T00:00:00Z"}'),
  ('c-user-empty','ag-1','{"id":"c-user-empty","agentId":"ag-1","title":"New chat","source":"user","createdAt":"2026-11-06T00:00:00Z","updatedAt":"2026-11-06T00:00:00Z"}'),
  ('c-auto','ag-1','{"id":"c-auto","agentId":"ag-1","title":"Daily Debt","source":"automation","createdAt":"2026-11-24T00:00:00Z","updatedAt":"2026-12-23T01:00:00Z"}'),
  ('c-works','ag-1','{"id":"c-works","agentId":"ag-1","title":"Works","source":"works","createdAt":"2026-12-04T00:00:00Z","updatedAt":"2026-12-16T00:00:00Z"}'),
  ('c-feishu','ag-1','{"id":"c-feishu","agentId":"ag-1","title":"Feishu Bot","source":"channel","channel":"feishu","createdAt":"2026-12-05T00:00:00Z","updatedAt":"2026-12-20T00:00:00Z"}'),
  ('c-legacy-main','ag-1','{"id":"c-legacy-main","agentId":"ag-1","title":"Legacy Main","source":"delegation","createdAt":"2026-11-10T00:00:00Z","updatedAt":"2026-11-12T00:00:00Z"}'),
  ('c-shared','ag-1','{"id":"c-shared","agentId":"ag-1","title":"Shared","source":"delegation","sharedScope":{"hubId":"h1","spaceId":"s1"},"createdAt":"2026-12-01T00:00:00Z","updatedAt":"2026-12-10T00:00:00Z"}'),
  ('c-local','ag-1','{"id":"c-local","agentId":"ag-1","title":"Local Secret","source":"user","localOnly":true,"createdAt":"2026-12-01T00:00:00Z","updatedAt":"2026-12-10T00:00:00Z"}'),
  ('c-notes-auto','ag-auto-only','{"id":"c-notes-auto","agentId":"ag-auto-only","title":"Daily Radar","source":"automation","createdAt":"2026-12-01T00:00:00Z","updatedAt":"2026-12-23T02:00:00Z"}');

INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES
  ('s-main','c-main','main','{"id":"s-main","chatId":"c-main","agentId":"ag-1","kind":"main"}','{"id":"s-main","chatId":"c-main","agentId":"ag-1","kind":"main","title":"say hi","unreadSequence":1}'),
  ('s-extra-topic','c-user-extra','topic','{"id":"s-extra-topic","chatId":"c-user-extra","agentId":"ag-1","kind":"topic","title":"Extra Topic"}','{"id":"s-extra-topic","chatId":"c-user-extra","agentId":"ag-1","kind":"topic","title":"Extra Topic","unreadSequence":2}'),
  ('s-auto-topic','c-auto','topic','{"id":"s-auto-topic","chatId":"c-auto","agentId":"ag-1","kind":"topic","title":"Daily Debt"}','{"id":"s-auto-topic","chatId":"c-auto","agentId":"ag-1","kind":"topic","title":"Daily Debt","unreadSequence":3}'),
  ('s-works-topic','c-works','topic','{"id":"s-works-topic","chatId":"c-works","agentId":"ag-1","kind":"topic","title":"Fix Bug"}','{"id":"s-works-topic","chatId":"c-works","agentId":"ag-1","kind":"topic","title":"Fix Bug","unreadSequence":4}'),
  ('s-feishu-topic','c-feishu','topic','{"id":"s-feishu-topic","chatId":"c-feishu","agentId":"ag-1","kind":"topic","title":"Feishu Thread"}','{"id":"s-feishu-topic","chatId":"c-feishu","agentId":"ag-1","kind":"topic","title":"Feishu Thread","unreadSequence":5}'),
  ('s-legacy-main','c-legacy-main','main','{"id":"s-legacy-main","chatId":"c-legacy-main","agentId":"ag-1","kind":"main"}','{"id":"s-legacy-main","chatId":"c-legacy-main","agentId":"ag-1","kind":"main","unreadSequence":6}'),
  ('s-legacy-srcrun','c-legacy-main','topic','{"id":"s-legacy-srcrun","chatId":"c-legacy-main","agentId":"ag-1","kind":"topic","sourceRunId":"r-legacy-main"}','{"id":"s-legacy-srcrun","chatId":"c-legacy-main","agentId":"ag-1","kind":"topic","unreadSequence":7}'),
  ('s-legacy-handoff','c-legacy-main','topic','{"id":"s-legacy-handoff","chatId":"c-legacy-main","agentId":"ag-1","kind":"topic","handoffFrom":{"sessionId":"s-legacy-main","kind":"main","upToSequence":6}}','{"id":"s-legacy-handoff","chatId":"c-legacy-main","agentId":"ag-1","kind":"topic","unreadSequence":8}'),
  ('s-shared-topic','c-shared','topic','{"id":"s-shared-topic","chatId":"c-shared","agentId":"ag-1","kind":"topic","title":"Shared Topic"}','{"id":"s-shared-topic","chatId":"c-shared","agentId":"ag-1","kind":"topic","unreadSequence":9}'),
  ('s-local-topic','c-local','topic','{"id":"s-local-topic","chatId":"c-local","agentId":"ag-1","kind":"topic","title":"Local Topic"}','{"id":"s-local-topic","chatId":"c-local","agentId":"ag-1","kind":"topic","unreadSequence":10}'),
  ('s-notes-topic','c-notes-auto','topic','{"id":"s-notes-topic","chatId":"c-notes-auto","agentId":"ag-auto-only","kind":"topic","title":"Daily Radar"}','{"id":"s-notes-topic","chatId":"c-notes-auto","agentId":"ag-auto-only","kind":"topic","unreadSequence":11}');

INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES
  ('r-main','s-main','c-main','ag-1','cmd-1','h1','completed','{"id":"r-main","sessionId":"s-main","chatId":"c-main","agentId":"ag-1","status":"completed","input":"hello","createdAt":"2026-11-18T00:00:00Z"}'),
  ('r-auto','s-auto-topic','c-auto','ag-1','cmd-2','h2','completed','{"id":"r-auto","sessionId":"s-auto-topic","chatId":"c-auto","agentId":"ag-1","status":"completed","input":"debt check report","attachments":[{"id":"att-1","chatId":"c-auto","name":"report.md","mediaType":"text/markdown","size":10}],"createdAt":"2026-12-23T01:00:00Z"}'),
  ('r-works','s-works-topic','c-works','ag-1','cmd-3','h3','completed','{"id":"r-works","sessionId":"s-works-topic","chatId":"c-works","agentId":"ag-1","status":"completed","input":"fix bug","createdAt":"2026-12-16T00:00:00Z"}'),
  ('r-feishu','s-feishu-topic','c-feishu','ag-1','cmd-4','h4','completed','{"id":"r-feishu","sessionId":"s-feishu-topic","chatId":"c-feishu","agentId":"ag-1","status":"completed","input":"ping from feishu","createdAt":"2026-12-20T00:00:00Z"}'),
  ('r-legacy-main','s-legacy-main','c-legacy-main','ag-1','cmd-5','h5','completed','{"id":"r-legacy-main","sessionId":"s-legacy-main","chatId":"c-legacy-main","agentId":"ag-1","status":"completed","input":"legacy main","createdAt":"2026-11-12T00:00:00Z"}'),
  ('r-notes','s-notes-topic','c-notes-auto','ag-auto-only','cmd-6','h6','completed','{"id":"r-notes","sessionId":"s-notes-topic","chatId":"c-notes-auto","agentId":"ag-auto-only","status":"completed","input":"radar digest","createdAt":"2026-12-23T02:00:00Z"}');

INSERT INTO run_messages(run_id,session_id,chat_id,agent_id,position,ordinal,role,status,created_at)
SELECT id, session_id, chat_id, agent_id, sequence, 0, 'user', status, json_extract(data,'$.createdAt') FROM runs;

INSERT INTO attachments(id,chat_id,data) VALUES
  ('att-1','c-auto','{"id":"att-1","chatId":"c-auto","name":"report.md","mediaType":"text/markdown","size":10}');
INSERT INTO run_attachments(run_id,attachment_id) VALUES ('r-auto','att-1');

INSERT INTO requests(id,run_id,chat_id,status,data) VALUES
  ('req-1','r-auto','c-auto','resolved','{"id":"req-1","runId":"r-auto","chatId":"c-auto","sessionId":"s-auto-topic","status":"resolved"}');

INSERT INTO automations(id,data,state,bound_chat_id,bound_chats) VALUES
  ('auto-debt','{"name":"Daily Debt","trigger":{"kind":"schedule"},"destination":{"mode":"topic","agentId":"ag-1"},"targets":[{"id":"t1","agentId":"ag-1"}]}','active','c-auto','{"t1":"c-auto"}'),
  ('auto-watch','{"name":"Watch Debt Topic","trigger":{"kind":"schedule"},"destination":{"mode":"session","agentId":"ag-1","chatId":"c-auto","sessionId":"s-auto-topic"},"sessionBound":true}','active',NULL,'{}'),
  ('auto-notes','{"name":"Daily Radar","trigger":{"kind":"schedule"},"destination":{"mode":"topic","agentId":"ag-auto-only"}}','active','c-notes-auto','{}');

INSERT INTO automation_runs(id,automation_id,name,trigger,created_at,run_id,status,agent_id) VALUES
  ('fire-1','auto-debt','Daily Debt','schedule','2026-12-23T01:00:00Z','r-auto','completed','ag-1'),
  ('fire-2','auto-notes','Daily Radar','schedule','2026-12-23T02:00:00Z','r-notes','completed','ag-auto-only');

INSERT INTO feishu_delivery_meta(run_id,data) VALUES
  ('r-feishu','{"botId":"bot-1","remoteChatId":"oc_grp1","chatType":"group"}');
INSERT INTO channel_routes(channel,bot_id,route_kind,route_key,chat_id,session_id,updated_at) VALUES
  ('feishu','bot-1','chat','dm','c-feishu','','2026-12-20T00:00:00Z'),
  ('feishu','bot-1','session','oc_grp1:thread','c-feishu','s-feishu-topic','2026-12-20T00:00:00Z');
INSERT INTO channel_connections(kind,data) VALUES
  ('feishu','{"Bots":[{"id":"bot-1","Binding":{"AgentID":"ag-1","LeverChatID":"c-feishu"},"settings":{"chatOverrides":[{"id":"ov-1","chatId":"oc_grp1","sessionMode":"pinned","targetChatId":"c-feishu","targetSessionId":"s-feishu-topic"}]}}]}');

INSERT INTO delegations(id,parent_run_id,request_key,input_hash,data) VALUES
  ('del-1','r-main','k1','h','{"id":"del-1","chatId":"c-works","sessionId":"s-works-topic","agentId":"ag-1"}');

INSERT INTO session_pr_watches(session_id,chat_id,agent_id,provider,host,repo,pr_number) VALUES
  ('s-auto-topic','c-auto','ag-1','github','github.com','o/r',42);
INSERT INTO pr_watch_alerts(id,session_id,chat_id,agent_id,dedupe_key,kind,status,data,created_at,updated_at) VALUES
  ('alert-1','s-auto-topic','c-auto','ag-1','dk1','ci','open','{}','2026-12-23T01:00:00Z','2026-12-23T01:00:00Z');

INSERT INTO note_handovers(note_id,agent_id,chat_id,one_click) VALUES
  ('note-1','ag-1','c-works',0);

DELETE FROM schema_migrations WHERE version >= 20;
PRAGMA user_version=19;`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := Open(dir)
	if err != nil {
		t.Fatalf("v19 -> v20 upgrade failed: %v", err)
	}

	// Verify FK integrity first.
	fkRows, err := upgraded.DB.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		upgraded.Close()
		t.Fatal(err)
	}
	if fkRows.Next() {
		var tbl, parent string
		var rowid, fkid int
		_ = fkRows.Scan(&tbl, &rowid, &parent, &fkid)
		fkRows.Close()
		upgraded.Close()
		t.Fatalf("foreign_key_check violation after v20 upgrade: table=%s rowid=%d parent=%s", tbl, rowid, parent)
	}
	fkRows.Close()

	// Check moved topics are now on c-main with preserved source/channel/automationId metadata.
	for _, tc := range []struct {
		sid       string
		wantChat  string
		wantSrc   string
		wantAuto  string
		wantCh    string
		wantBotID string
	}{
		{"s-extra-topic", "c-main", "", "", "", ""},
		{"s-auto-topic", "c-main", "automation", "auto-debt", "", ""},
		{"s-works-topic", "c-main", "works", "", "", ""},
		{"s-feishu-topic", "c-main", "channel", "", "feishu", "bot-1"},
		{"s-legacy-srcrun", "c-legacy-main", "", "", "", ""},
		{"s-legacy-handoff", "c-legacy-main", "", "", "", ""},
		{"s-shared-topic", "c-shared", "", "", "", ""},
		{"s-local-topic", "c-local", "", "", "", ""},
	} {
		var chatID, dataChatID, actChatID, src, autoID, ch, botID string
		if err := upgraded.DB.QueryRowContext(ctx, `SELECT chat_id,
  COALESCE(json_extract(data,'$.chatId'),''),
  COALESCE(json_extract(activity,'$.chatId'),''),
  COALESCE(json_extract(data,'$.source'),''),
  COALESCE(json_extract(data,'$.automationId'),''),
  COALESCE(json_extract(data,'$.channel.channel'),''),
  COALESCE(json_extract(data,'$.channel.botId'),'')
FROM sessions WHERE id=?`, tc.sid).Scan(&chatID, &dataChatID, &actChatID, &src, &autoID, &ch, &botID); err != nil {
			upgraded.Close()
			t.Fatalf("read session %s: %v", tc.sid, err)
		}
		if chatID != tc.wantChat || dataChatID != tc.wantChat || actChatID != tc.wantChat {
			upgraded.Close()
			t.Fatalf("session %s chatIds = (%s, %s, %s), want %s", tc.sid, chatID, dataChatID, actChatID, tc.wantChat)
		}
		if src != tc.wantSrc || autoID != tc.wantAuto || ch != tc.wantCh || botID != tc.wantBotID {
			upgraded.Close()
			t.Fatalf("session %s metadata = (src=%q auto=%q ch=%q bot=%q), want (%q %q %q %q)",
				tc.sid, src, autoID, ch, botID, tc.wantSrc, tc.wantAuto, tc.wantCh, tc.wantBotID)
		}
	}

	// Emptied legacy chats must be deleted; preserved chats must remain.
	for _, gone := range []string{"c-user-extra", "c-user-empty", "c-auto", "c-works", "c-feishu", "c-notes-auto"} {
		var exists bool
		if err := upgraded.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM chats WHERE id=?)", gone).Scan(&exists); err != nil || exists {
			upgraded.Close()
			t.Fatalf("expected emptied legacy chat %s to be deleted (exists=%v err=%v)", gone, exists, err)
		}
	}
	for _, kept := range []string{"c-main", "c-legacy-main", "c-shared", "c-local"} {
		var exists bool
		if err := upgraded.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM chats WHERE id=?)", kept).Scan(&exists); err != nil || !exists {
			upgraded.Close()
			t.Fatalf("expected chat %s to remain (exists=%v err=%v)", kept, exists, err)
		}
	}

	// Automation-only agent should have received a new canonical direct user Chat holding its topic.
	var notesChatID, notesChatSource string
	if err := upgraded.DB.QueryRowContext(ctx, `SELECT c.id, COALESCE(json_extract(c.data,'$.source'),'')
FROM sessions s JOIN chats c ON c.id=s.chat_id WHERE s.id='s-notes-topic'`).Scan(&notesChatID, &notesChatSource); err != nil {
		upgraded.Close()
		t.Fatalf("read notes migrated chat: %v", err)
	}
	if notesChatID == "c-notes-auto" || notesChatSource != "user" {
		upgraded.Close()
		t.Fatalf("notes topic chat = (%s, %q), want new canonical user chat", notesChatID, notesChatSource)
	}

	// All auxiliary references (runs, run_messages, attachments, requests, watches, routes, delegations, automations, channel_connections, note_handovers) must match c-main.
	var runChat, runAttChat, msgChat, attChat, reqChat, watchChat, alertChat, routeChat, routeSessChat, delChat string
	var autoBound, autoBoundChats, watchDestChat, notesAutoBound, feishuConn string
	var noteHandoverChat sql.NullString
	checks := []struct {
		q    string
		dest any
	}{
		{"SELECT chat_id FROM runs WHERE id='r-auto'", &runChat},
		{"SELECT json_extract(data,'$.attachments[0].chatId') FROM runs WHERE id='r-auto'", &runAttChat},
		{"SELECT chat_id FROM run_messages WHERE run_id='r-auto'", &msgChat},
		{"SELECT chat_id FROM attachments WHERE id='att-1'", &attChat},
		{"SELECT chat_id FROM requests WHERE id='req-1'", &reqChat},
		{"SELECT chat_id FROM session_pr_watches WHERE session_id='s-auto-topic'", &watchChat},
		{"SELECT chat_id FROM pr_watch_alerts WHERE id='alert-1'", &alertChat},
		{"SELECT chat_id FROM channel_routes WHERE route_kind='chat' AND bot_id='bot-1'", &routeChat},
		{"SELECT chat_id FROM channel_routes WHERE route_kind='session' AND session_id='s-feishu-topic'", &routeSessChat},
		{"SELECT json_extract(data,'$.chatId') FROM delegations WHERE id='del-1'", &delChat},
		{"SELECT bound_chat_id FROM automations WHERE id='auto-debt'", &autoBound},
		{"SELECT json_extract(bound_chats,'$.t1') FROM automations WHERE id='auto-debt'", &autoBoundChats},
		{"SELECT json_extract(data,'$.destination.chatId') FROM automations WHERE id='auto-watch'", &watchDestChat},
		{"SELECT bound_chat_id FROM automations WHERE id='auto-notes'", &notesAutoBound},
		{"SELECT data FROM channel_connections WHERE kind='feishu'", &feishuConn},
		{"SELECT chat_id FROM note_handovers WHERE note_id='note-1'", &noteHandoverChat},
	}
	for _, c := range checks {
		if err := upgraded.DB.QueryRowContext(ctx, c.q).Scan(c.dest); err != nil {
			upgraded.Close()
			t.Fatalf("query %q failed: %v", c.q, err)
		}
	}
	for name, got := range map[string]string{
		"runs.chat_id":            runChat,
		"runs.attachments.chatId": runAttChat,
		"run_messages.chat_id":    msgChat,
		"attachments.chat_id":     attChat,
		"requests.chat_id":        reqChat,
		"session_pr_watches":      watchChat,
		"pr_watch_alerts":         alertChat,
		"channel_routes.chat":     routeChat,
		"channel_routes.session":  routeSessChat,
		"delegations.chatId":      delChat,
		"automations.bound_chat":  autoBound,
		"automations.bound_chats": autoBoundChats,
		"automations.watch.chat":  watchDestChat,
	} {
		if got != "c-main" {
			upgraded.Close()
			t.Fatalf("%s = %q, want c-main", name, got)
		}
	}
	if notesAutoBound != notesChatID {
		upgraded.Close()
		t.Fatalf("auto-notes bound_chat_id = %q, want %q", notesAutoBound, notesChatID)
	}
	if noteHandoverChat.Valid {
		upgraded.Close()
		t.Fatalf("note_handovers.chat_id = %q, want NULL", noteHandoverChat.String)
	}
	if !strings.Contains(feishuConn, `"LeverChatID":"c-main"`) || !strings.Contains(feishuConn, `"targetChatId":"c-main"`) {
		upgraded.Close()
		t.Fatalf("channel_connections not repointed to c-main: %s", feishuConn)
	}

	// Canonical ChatPage and message search must now include the moved automation topic.
	page, err := upgraded.ChatPage(ctx, "c-main", 0, 50)
	if err != nil {
		upgraded.Close()
		t.Fatalf("ChatPage(c-main): %v", err)
	}
	foundAutoInPage := false
	for _, sess := range page.Sessions {
		if sess.ID == "s-auto-topic" {
			foundAutoInPage = true
			break
		}
	}
	if !foundAutoInPage {
		upgraded.Close()
		t.Fatalf("expected s-auto-topic in c-main ChatPage, got %+v", page.Sessions)
	}
	foundInSearch := false
	if err := upgraded.WalkSearchableMessages(ctx, MessageSearchFilter{Query: "debt check", ChatID: "c-main"}, func(msg IndexedMessage) (bool, error) {
		if msg.RunID == "r-auto" && msg.ChatID == "c-main" {
			foundInSearch = true
			return false, nil
		}
		return true, nil
	}); err != nil || !foundInSearch {
		upgraded.Close()
		t.Fatalf("expected moved run in c-main message search: found=%v err=%v", foundInSearch, err)
	}

	// Re-running v19 -> v20 must be idempotent.
	if _, err := upgraded.DB.ExecContext(ctx, "DELETE FROM schema_migrations WHERE version >= 20; PRAGMA user_version=19;"); err != nil {
		upgraded.Close()
		t.Fatal(err)
	}
	if err := upgraded.Close(); err != nil {
		t.Fatal(err)
	}
	reupgraded, err := Open(dir)
	if err != nil {
		t.Fatalf("idempotent v19 -> v20 re-run failed: %v", err)
	}
	defer reupgraded.Close()
	var finalChatID string
	if err := reupgraded.DB.QueryRowContext(ctx, "SELECT chat_id FROM sessions WHERE id='s-auto-topic'").Scan(&finalChatID); err != nil || finalChatID != "c-main" {
		t.Fatalf("after idempotent re-run s-auto-topic chat_id = %q (%v), want c-main", finalChatID, err)
	}
}

func TestUpgradedSchemaHasAllFreshTablesAndColumns(t *testing.T) {
	fresh, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()

	// Build a legacy pre-v6 database and upgrade through every migration step.
	upgradedDir := t.TempDir()
	seed, err := OpenConnection(upgradedDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Exec(`CREATE TABLE agents(id TEXT PRIMARY KEY, data TEXT NOT NULL); PRAGMA user_version=0;`); err != nil {
		seed.Close()
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := Open(upgradedDir)
	if err != nil {
		t.Fatalf("upgrade pre-v6 database: %v", err)
	}
	defer upgraded.Close()

	rows, err := fresh.ReadDB().Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name NOT LIKE '%_fts_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		tables = append(tables, table)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		t.Fatal(err)
	}
	rows.Close()

	for _, table := range tables {
		exists, err := TableExists(upgraded.ReadDB(), table)
		if err != nil || !exists {
			t.Fatalf("upgraded DB missing table %q (err=%v)", table, err)
		}
		fCols, err := fresh.ReadDB().Query("SELECT name FROM pragma_table_xinfo(?)", table)
		if err != nil {
			t.Fatal(err)
		}
		var cols []string
		for fCols.Next() {
			var col string
			if err := fCols.Scan(&col); err != nil {
				fCols.Close()
				t.Fatal(err)
			}
			cols = append(cols, col)
		}
		if err := fCols.Err(); err != nil {
			fCols.Close()
			t.Fatal(err)
		}
		fCols.Close()
		for _, col := range cols {
			var hasCol bool
			if err := upgraded.ReadDB().QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_xinfo(?) WHERE name=?)", table, col).Scan(&hasCol); err != nil || !hasCol {
				t.Fatalf("upgraded DB table %q missing column %q (err=%v)", table, col, err)
			}
		}
	}
}

func TestUpgradeV23DropsSessionRecapsTable(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`
CREATE TABLE session_recaps(
  session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
  after_run_id TEXT NOT NULL,
  after_sequence INTEGER NOT NULL DEFAULT 0,
  ask TEXT NOT NULL DEFAULT '',
  recap TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  dismissed_at TEXT NOT NULL DEFAULT ''
);
DELETE FROM schema_migrations WHERE version >= 24;
PRAGMA user_version=23;`); err != nil {
		s.Close()
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := Open(dir)
	if err != nil {
		t.Fatalf("upgrade from v23: %v", err)
	}
	defer upgraded.Close()

	var ver int
	if err := upgraded.ReadDB().QueryRow("PRAGMA user_version").Scan(&ver); err != nil || ver != CurrentSchemaVersion {
		t.Fatalf("user_version = %d (%v), want %d", ver, err, CurrentSchemaVersion)
	}
	if exists, err := TableExists(upgraded.ReadDB(), "session_recaps"); err != nil || exists {
		t.Fatalf("expected session_recaps dropped: exists=%v err=%v", exists, err)
	}
}
