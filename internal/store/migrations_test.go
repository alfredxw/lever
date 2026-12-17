package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
