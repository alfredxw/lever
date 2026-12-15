package store

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"errors"

	p "lever/internal/remoteproto"
)

const remoteCoreSchema = `
CREATE TABLE IF NOT EXISTS remote_identity(singleton INTEGER PRIMARY KEY CHECK(singleton=1),id TEXT NOT NULL,key BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS remote_memberships(hub TEXT NOT NULL,space TEXT NOT NULL,origin TEXT NOT NULL,credential TEXT NOT NULL,epoch TEXT NOT NULL,lan INTEGER NOT NULL DEFAULT 0,policy INTEGER NOT NULL DEFAULT 0,expose_all INTEGER NOT NULL DEFAULT 0,allow_delegation INTEGER NOT NULL DEFAULT 1,last_notice_seq INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(hub,space));
CREATE TABLE IF NOT EXISTS hub_exposed_agents(hub TEXT NOT NULL,space TEXT NOT NULL,agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,PRIMARY KEY(hub,space,agent_id),FOREIGN KEY(hub,space) REFERENCES remote_memberships ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS remote_trusted_controllers(hub TEXT NOT NULL,space TEXT NOT NULL,controller TEXT NOT NULL,pub BLOB NOT NULL,name TEXT NOT NULL,cloud_account_id TEXT NOT NULL DEFAULT '',expires_at INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(hub,space,controller),FOREIGN KEY(hub,space) REFERENCES remote_memberships ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS remote_commands(hub TEXT NOT NULL,space TEXT NOT NULL,id TEXT NOT NULL,digest TEXT NOT NULL,receipt TEXT NOT NULL,PRIMARY KEY(hub,space,id));
CREATE TABLE IF NOT EXISTS peer_delegation_reviews(hub TEXT NOT NULL,space TEXT NOT NULL,id TEXT PRIMARY KEY,intent TEXT NOT NULL,grant TEXT NOT NULL,receipt TEXT NOT NULL,FOREIGN KEY(hub,space) REFERENCES remote_memberships ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS remote_browse_roots(id TEXT PRIMARY KEY,name TEXT NOT NULL,path TEXT NOT NULL UNIQUE);
CREATE TABLE IF NOT EXISTS remote_access(hub TEXT NOT NULL,space TEXT NOT NULL,level TEXT NOT NULL CHECK(level IN ('chat','workspace','admin')),read_only INTEGER NOT NULL DEFAULT 0,confirm INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(hub,space),FOREIGN KEY(hub,space) REFERENCES remote_memberships ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS remote_pending_controllers(hub TEXT NOT NULL,space TEXT NOT NULL,controller TEXT NOT NULL,pub BLOB NOT NULL,name TEXT NOT NULL,PRIMARY KEY(hub,space,controller),FOREIGN KEY(hub,space) REFERENCES remote_memberships ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS remote_pending_peers(hub TEXT NOT NULL,space TEXT NOT NULL,controller TEXT NOT NULL,receipt TEXT NOT NULL,PRIMARY KEY(hub,space,controller),FOREIGN KEY(hub,space,controller) REFERENCES remote_pending_controllers ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS remote_peers(node_id TEXT PRIMARY KEY, membership TEXT NOT NULL, grant TEXT NOT NULL, address TEXT NOT NULL, name TEXT NOT NULL, platform TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS remote_ssh_peers(node_id TEXT PRIMARY KEY REFERENCES remote_peers(node_id) ON DELETE CASCADE, ssh_host TEXT NOT NULL, remote_bin TEXT NOT NULL DEFAULT '', remote_os TEXT NOT NULL DEFAULT '', remote_arch TEXT NOT NULL DEFAULT '', remote_version TEXT NOT NULL DEFAULT '', last_error TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS remote_mailbox(hub TEXT NOT NULL,space TEXT NOT NULL,id TEXT NOT NULL,result TEXT NOT NULL,PRIMARY KEY(hub,space,id),FOREIGN KEY(hub,space) REFERENCES remote_memberships ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS remote_push_devices(hub TEXT NOT NULL,space TEXT NOT NULL,controller TEXT NOT NULL,platform TEXT NOT NULL DEFAULT 'ios',token TEXT NOT NULL,apns_env TEXT NOT NULL DEFAULT '',locale TEXT NOT NULL DEFAULT '',seal_key BLOB NOT NULL,silence_when_desktop_active INTEGER NOT NULL DEFAULT 1,notify_requests INTEGER NOT NULL DEFAULT 1,notify_alerts INTEGER NOT NULL DEFAULT 1,notify_results INTEGER NOT NULL DEFAULT 1,notify_failures INTEGER NOT NULL DEFAULT 1,PRIMARY KEY(hub,space,controller),FOREIGN KEY(hub,space,controller) REFERENCES remote_trusted_controllers(hub,space,controller) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS remote_live_activity_devices(hub TEXT NOT NULL,space TEXT NOT NULL,controller TEXT NOT NULL,platform TEXT NOT NULL DEFAULT 'ios',start_token TEXT NOT NULL DEFAULT '',apns_env TEXT NOT NULL DEFAULT '',locale TEXT NOT NULL DEFAULT '',mode TEXT NOT NULL DEFAULT 'always',silence INTEGER NOT NULL DEFAULT 0,last_start_sent INTEGER NOT NULL DEFAULT 0,start_retry_after INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(hub,space,controller),FOREIGN KEY(hub,space,controller) REFERENCES remote_trusted_controllers(hub,space,controller) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS remote_live_activities(hub TEXT NOT NULL,space TEXT NOT NULL,controller TEXT NOT NULL,activity TEXT NOT NULL,token TEXT NOT NULL,apns_env TEXT NOT NULL DEFAULT '',lifecycle TEXT NOT NULL DEFAULT 'active',phase TEXT NOT NULL DEFAULT '',running_count INTEGER NOT NULL DEFAULT 0,waiting_count INTEGER NOT NULL DEFAULT 0,completed_count INTEGER NOT NULL DEFAULT 0,failed_count INTEGER NOT NULL DEFAULT 0,started_at INTEGER NOT NULL DEFAULT 0,created_at INTEGER NOT NULL DEFAULT 0,dismiss_at INTEGER NOT NULL DEFAULT 0,last_sent INTEGER NOT NULL DEFAULT 0,last_apns_ts INTEGER NOT NULL DEFAULT 0,alert_pending INTEGER NOT NULL DEFAULT 0,due INTEGER NOT NULL DEFAULT 0,attempts INTEGER NOT NULL DEFAULT 0,revision INTEGER NOT NULL DEFAULT 1,expires INTEGER NOT NULL,PRIMARY KEY(hub,space,controller),FOREIGN KEY(hub,space,controller) REFERENCES remote_trusted_controllers(hub,space,controller) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS remote_push_outbox(id INTEGER PRIMARY KEY AUTOINCREMENT,hub TEXT NOT NULL,space TEXT NOT NULL,controller TEXT NOT NULL,kind TEXT NOT NULL,object TEXT NOT NULL,status TEXT NOT NULL,due INTEGER NOT NULL,expires INTEGER NOT NULL,attempts INTEGER NOT NULL DEFAULT 0,UNIQUE(hub,space,controller,kind,object),FOREIGN KEY(hub,space,controller) REFERENCES remote_push_devices(hub,space,controller) ON DELETE CASCADE);
`

const remoteLegacyDropsDDL = `
DROP TABLE IF EXISTS remote_lan_nonces;
DROP TABLE IF EXISTS shared_sync_log;
DROP TABLE IF EXISTS remote_replay_bounds;
DROP TABLE IF EXISTS lan_proposals;
DROP TABLE IF EXISTS remote_private_chats;
DROP TABLE IF EXISTS remote_note_tasks;
DROP TABLE IF EXISTS remote_control_permissions;
`

const remoteViewsDDL = `CREATE VIEW IF NOT EXISTS peer_agents AS
	SELECT m.hub,m.space,a.id AS agent_id FROM remote_memberships m JOIN agents a
	WHERE NOT coalesce(json_extract(a.data,'$.archived'),0) AND NOT coalesce(json_extract(a.data,'$.localOnly'),0)
	AND (m.expose_all OR EXISTS(SELECT 1 FROM hub_exposed_agents e WHERE (e.hub,e.space,e.agent_id)=(m.hub,m.space,a.id)));
CREATE VIEW IF NOT EXISTS peer_chats AS
	SELECT a.hub,a.space,a.agent_id,c.id AS chat_id FROM peer_agents a JOIN chats c ON c.agent_id=a.agent_id
	WHERE NOT coalesce(json_extract(c.data,'$.localOnly'),0)
	AND (json_extract(c.data,'$.sharedScope') IS NULL OR
	(json_extract(c.data,'$.sharedScope.hubId'),json_extract(c.data,'$.sharedScope.spaceId'))=(a.hub,a.space));`

func initRemoteSchemaTx(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, remoteCoreSchema); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, remoteLegacyDropsDDL); err != nil {
		return err
	}
	for _, table := range []string{"chats", "sessions", "runs", "requests", "agents", "working_copies", "hub_exposed_agents"} {
		for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
			if _, err := tx.ExecContext(ctx, "DROP TRIGGER IF EXISTS share_"+table+"_"+op); err != nil {
				return err
			}
		}
	}
	for _, table := range []string{"runs", "requests"} {
		for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
			if _, err := tx.ExecContext(ctx, "DROP TRIGGER IF EXISTS share_"+table+"_session_"+op); err != nil {
				return err
			}
		}
	}
	var hasExposeAll bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('remote_memberships') WHERE name='expose_all')").Scan(&hasExposeAll); err != nil {
		return err
	}
	if !hasExposeAll {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE remote_memberships ADD COLUMN expose_all INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, remoteViewsDDL); err != nil {
		return err
	}
	if err := dropLegacyPeerCheckpoints(tx); err != nil {
		return err
	}
	var hasAllowDelegation bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('remote_memberships') WHERE name='allow_delegation')").Scan(&hasAllowDelegation); err != nil {
		return err
	}
	if !hasAllowDelegation {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE remote_memberships ADD COLUMN allow_delegation INTEGER NOT NULL DEFAULT 1"); err != nil {
			return err
		}
	}
	var hasLastNoticeSeq bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('remote_memberships') WHERE name='last_notice_seq')").Scan(&hasLastNoticeSeq); err != nil {
		return err
	}
	if !hasLastNoticeSeq {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE remote_memberships ADD COLUMN last_notice_seq INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE remote_memberships SET last_notice_seq=COALESCE((SELECT MAX(sequence) FROM events),0)"); err != nil {
			return err
		}
	}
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
	for _, table := range []string{"remote_push_devices", "remote_live_activity_devices", "remote_live_activities"} {
		var hasAPNsEnv bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name='apns_env')", table).Scan(&hasAPNsEnv); err != nil {
			return err
		}
		if !hasAPNsEnv {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN apns_env TEXT NOT NULL DEFAULT ''"); err != nil {
				return err
			}
		}
	}
	for _, table := range []string{"remote_push_devices", "remote_live_activity_devices"} {
		var hasLocale bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name='locale')", table).Scan(&hasLocale); err != nil {
			return err
		}
		if !hasLocale {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN locale TEXT NOT NULL DEFAULT ''"); err != nil {
				return err
			}
		}
	}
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

func (s *Store) loadRemoteIdentity(ctx context.Context) error {
	var id string
	err := s.DB.QueryRowContext(ctx, "SELECT id FROM remote_identity").Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		_, key, genErr := ed25519.GenerateKey(rand.Reader)
		if genErr != nil {
			return genErr
		}
		id = p.NewID()
		if err := s.Write(ctx, func(tx *sql.Tx) error {
			_, execErr := tx.ExecContext(ctx, "INSERT INTO remote_identity VALUES(1,?,?)", id, []byte(key))
			return execErr
		}); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	s.DeviceID = id
	return nil
}
