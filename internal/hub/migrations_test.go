package hub

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"lever/internal/sqlitedb"
)

func TestHubSchemaVersionMigrationBackupAndDowngradeGuard(t *testing.T) {
	dir := t.TempDir()
	h, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var ver, syncMode int
	if err := h.db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil || ver != CurrentSchemaVersion {
		t.Fatalf("fresh hub user_version = %d (%v), want %d", ver, err, CurrentSchemaVersion)
	}
	if err := h.db.QueryRow("PRAGMA synchronous").Scan(&syncMode); err != nil || syncMode != 1 {
		t.Fatalf("hub synchronous = %d (%v), want 1 (NORMAL)", syncMode, err)
	}
	if h.readDB == nil {
		t.Fatal("expected Hub readDB pool to be open")
	}

	// Verify backup and restore accept v2 snapshots.
	bak := filepath.Join(t.TempDir(), "hub.tar.gz")
	if err := Backup(dir, bak); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	// Simulate a v0.5.0 Hub DB (user_version=1, old push_outbox without payload, legacy node_hot_pages).
	if _, err := h.db.Exec(`
DROP TABLE push_outbox;
CREATE TABLE push_outbox(
  id INTEGER PRIMARY KEY,
  space_id TEXT NOT NULL,
  recipient TEXT NOT NULL,
  host TEXT NOT NULL,
  kind TEXT NOT NULL,
  object TEXT NOT NULL,
  status TEXT NOT NULL,
  due INTEGER NOT NULL,
  expires INTEGER NOT NULL,
  attempts INTEGER NOT NULL DEFAULT 0,
  source_page TEXT NOT NULL DEFAULT ''
);
CREATE TABLE node_hot_pages(space_id TEXT, device_id TEXT, path TEXT);
DELETE FROM schema_migrations;
PRAGMA user_version=1;`); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := Open(dir)
	if err != nil {
		t.Fatalf("upgrade v1 Hub DB: %v", err)
	}
	if err := upgraded.db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil || ver != CurrentSchemaVersion {
		t.Fatalf("upgraded user_version = %d (%v), want %d", ver, err, CurrentSchemaVersion)
	}
	var hasPayload, hasHotPages bool
	if err := upgraded.db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('push_outbox') WHERE name='payload')").Scan(&hasPayload); err != nil || !hasPayload {
		t.Fatalf("expected upgraded push_outbox.payload column: %v %v", hasPayload, err)
	}
	if err := upgraded.db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='node_hot_pages')").Scan(&hasHotPages); err != nil || hasHotPages {
		t.Fatalf("expected node_hot_pages dropped: %v %v", hasHotPages, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hub.db.pre-v3.bak")); err != nil {
		t.Fatalf("expected pre-migration backup snapshot: %v", err)
	}

	// Simulate an existing v2 Hub DB predating notify_alerts on push tables.
	if _, err := upgraded.db.Exec(`
DROP TABLE push_outbox;
DROP TABLE push_devices;
CREATE TABLE push_devices(space_id TEXT NOT NULL,device_id TEXT NOT NULL,platform TEXT NOT NULL,token TEXT NOT NULL,seal_key BLOB NOT NULL,silence_when_desktop_active INTEGER NOT NULL DEFAULT 1,notify_requests INTEGER NOT NULL DEFAULT 1,notify_results INTEGER NOT NULL DEFAULT 1,notify_failures INTEGER NOT NULL DEFAULT 1,live_activity_mode TEXT NOT NULL DEFAULT 'always',live_activity_silence INTEGER NOT NULL DEFAULT 0,live_start_token TEXT NOT NULL DEFAULT '',last_start_sent INTEGER NOT NULL DEFAULT 0,apns_env TEXT NOT NULL DEFAULT '',locale TEXT NOT NULL DEFAULT '',PRIMARY KEY(space_id,device_id),UNIQUE(platform,token),FOREIGN KEY(space_id,device_id) REFERENCES devices);
CREATE TABLE push_outbox(id INTEGER PRIMARY KEY AUTOINCREMENT,space_id TEXT NOT NULL,recipient TEXT NOT NULL,host TEXT NOT NULL,event_id TEXT NOT NULL,kind TEXT NOT NULL,payload TEXT NOT NULL,due INTEGER NOT NULL,expires INTEGER NOT NULL,attempts INTEGER NOT NULL DEFAULT 0,UNIQUE(space_id,recipient,host,event_id),FOREIGN KEY(space_id,recipient) REFERENCES push_devices ON DELETE CASCADE);
DROP TABLE webpush_subscriptions;
CREATE TABLE webpush_subscriptions(user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,session_id TEXT NOT NULL,endpoint TEXT NOT NULL,p256dh TEXT NOT NULL,auth TEXT NOT NULL,notify_requests INTEGER NOT NULL DEFAULT 1,notify_results INTEGER NOT NULL DEFAULT 1,notify_failures INTEGER NOT NULL DEFAULT 1,updated_at INTEGER NOT NULL DEFAULT 0,locale TEXT NOT NULL DEFAULT '',PRIMARY KEY(user_id,session_id));
DELETE FROM schema_migrations WHERE version >= 3;
PRAGMA user_version=2;`); err != nil {
		t.Fatal(err)
	}
	if err := upgraded.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err = Open(dir)
	if err != nil {
		t.Fatalf("upgrade v2 Hub DB: %v", err)
	}
	for _, table := range []string{"push_devices", "webpush_subscriptions"} {
		var hasNotifyAlerts bool
		if err := upgraded.db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name='notify_alerts')", table).Scan(&hasNotifyAlerts); err != nil || !hasNotifyAlerts {
			t.Fatalf("expected v2->v3 migration to add %s.notify_alerts: exists=%v err=%v", table, hasNotifyAlerts, err)
		}
	}

	// Simulate downgrade: bump version above CurrentSchemaVersion and verify Hub fails closed.
	if _, err := upgraded.db.Exec("PRAGMA user_version=4"); err != nil {
		t.Fatal(err)
	}
	if err := upgraded.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); !errors.Is(err, sqlitedb.ErrSchemaTooNew) {
		t.Fatalf("expected ErrSchemaTooNew on v3 Hub DB, got %v", err)
	}

	// Restore valid v2 backup into a fresh directory.
	restoredDir := t.TempDir()
	if err := Restore(restoredDir, bak); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	restored, err := Open(restoredDir)
	if err != nil {
		t.Fatalf("Open restored Hub: %v", err)
	}
	_ = restored.Close()
}
