package store

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	p "lever/internal/remoteproto"
)

const (
	HostSecretNamespace = "host"
	remoteIdentityKey   = "remote_identity"
	RelaySecretVaultKey = "relay_secret"
	CloudTokensVaultKey = "cloud_tokens"
)

const remoteSSHSharesDDL = `CREATE TABLE IF NOT EXISTS remote_ssh_shares(node_id TEXT PRIMARY KEY REFERENCES remote_ssh_peers(node_id) ON DELETE CASCADE, account_id TEXT NOT NULL);`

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

// RemotePrivateKey returns a copy of this Host's Ed25519 private key from the
// encrypted secret store.
func (s *Store) RemotePrivateKey() (ed25519.PrivateKey, error) {
	if s == nil || len(s.remotePriv) != ed25519.PrivateKeySize {
		return nil, errors.New("host identity private key unavailable")
	}
	return slices.Clone(s.remotePriv), nil
}

// RemotePublicKey returns a copy of this Host's Ed25519 public key.
func (s *Store) RemotePublicKey() (ed25519.PublicKey, error) {
	if s == nil || len(s.remotePub) != ed25519.PublicKeySize {
		return nil, errors.New("host identity public key unavailable")
	}
	return slices.Clone(s.remotePub), nil
}

// PushSealSecretKey returns the vault key name for a remote push device seal key.
func PushSealSecretKey(hub, space, controller string) string {
	return "push-seal:" + hub + ":" + space + ":" + controller
}

func (s *Store) loadRemoteIdentity(ctx context.Context) error {
	var id string
	var dbKey []byte
	err := s.DB.QueryRowContext(ctx, "SELECT id, key FROM remote_identity WHERE singleton=1").Scan(&id, &dbKey)
	if errors.Is(err, sql.ErrNoRows) {
		pub, priv, genErr := ed25519.GenerateKey(rand.Reader)
		if genErr != nil {
			return genErr
		}
		id = p.NewID()
		if err := s.Secrets.Set(HostSecretNamespace, remoteIdentityKey, []byte(priv)); err != nil {
			clear(priv)
			return fmt.Errorf("persist host identity key: %w", err)
		}
		if err := s.Write(ctx, func(tx *sql.Tx) error {
			_, execErr := tx.ExecContext(ctx, "INSERT INTO remote_identity VALUES(1,?,?)", id, []byte(pub))
			return execErr
		}); err != nil {
			_ = s.Secrets.Delete(HostSecretNamespace, remoteIdentityKey)
			clear(priv)
			return err
		}
		s.DeviceID = id
		s.remotePriv = priv
		s.remotePub = pub
		return s.migrateLegacySQLiteSecrets(ctx)
	}
	if err != nil {
		return err
	}

	switch len(dbKey) {
	case ed25519.PrivateKeySize:
		// One-shot migration from legacy plaintext SQLite storage into the
		// encrypted secret store; keep only the 32-byte public key in SQLite.
		priv := ed25519.PrivateKey(slices.Clone(dbKey))
		pub := ed25519.PublicKey(slices.Clone(priv[32:]))
		if err := s.Secrets.Set(HostSecretNamespace, remoteIdentityKey, []byte(priv)); err != nil {
			clear(priv)
			return fmt.Errorf("migrate host identity key: %w", err)
		}
		verify, ok, err := s.Secrets.Get(HostSecretNamespace, remoteIdentityKey)
		if err != nil || !ok || !bytes.Equal(verify, priv) {
			clear(verify)
			clear(priv)
			return errors.New("verify migrated host identity key failed")
		}
		clear(verify)
		if err := s.Write(ctx, func(tx *sql.Tx) error {
			_, execErr := tx.ExecContext(ctx, "UPDATE remote_identity SET key=? WHERE singleton=1", []byte(pub))
			return execErr
		}); err != nil {
			clear(priv)
			return err
		}
		s.DeviceID = id
		s.remotePriv = priv
		s.remotePub = pub
	case ed25519.PublicKeySize:
		rawPriv, ok, err := s.Secrets.Get(HostSecretNamespace, remoteIdentityKey)
		if err != nil {
			return fmt.Errorf("load host identity key: %w", err)
		}
		if !ok || len(rawPriv) != ed25519.PrivateKeySize {
			clear(rawPriv)
			return errors.New("host identity private key is missing from secret store")
		}
		if !bytes.Equal(rawPriv[32:], dbKey) {
			clear(rawPriv)
			return errors.New("host identity private key does not match stored public key")
		}
		s.DeviceID = id
		s.remotePriv = ed25519.PrivateKey(rawPriv)
		s.remotePub = ed25519.PublicKey(slices.Clone(dbKey))
	default:
		return fmt.Errorf("unexpected remote_identity key length %d", len(dbKey))
	}
	return s.migrateLegacySQLiteSecrets(ctx)
}

func (s *Store) migrateLegacySQLiteSecrets(ctx context.Context) error {
	if err := s.migrateLegacyPushSealKeys(ctx); err != nil {
		return err
	}
	return s.migrateLegacyRemoteSettingSecrets(ctx)
}

func (s *Store) migrateLegacyPushSealKeys(ctx context.Context) error {
	rows, err := s.DB.QueryContext(ctx, "SELECT hub, space, controller, seal_key FROM remote_push_devices WHERE length(seal_key) > 0")
	if err != nil {
		return err
	}
	type legacySeal struct {
		hub, space, controller string
		key                    []byte
	}
	var items []legacySeal
	for rows.Next() {
		var it legacySeal
		if err := rows.Scan(&it.hub, &it.space, &it.controller, &it.key); err != nil {
			rows.Close()
			return err
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(items) == 0 {
		return nil
	}
	for _, it := range items {
		if err := s.Secrets.Set(HostSecretNamespace, PushSealSecretKey(it.hub, it.space, it.controller), it.key); err != nil {
			return fmt.Errorf("migrate push seal key: %w", err)
		}
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		for _, it := range items {
			if _, err := tx.ExecContext(ctx, "UPDATE remote_push_devices SET seal_key=x'' WHERE hub=? AND space=? AND controller=?", it.hub, it.space, it.controller); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) migrateLegacyRemoteSettingSecrets(ctx context.Context) error {
	// 1. Migrate standalone relay secret out of settings['remote_relay_config'].
	var relayRaw string
	if err := s.DB.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='remote_relay_config'").Scan(&relayRaw); err == nil && relayRaw != "" {
		var obj map[string]any
		if json.Unmarshal([]byte(relayRaw), &obj) == nil {
			if sec, _ := obj["secret"].(string); sec != "" {
				if err := s.Secrets.Set(HostSecretNamespace, RelaySecretVaultKey, []byte(sec)); err != nil {
					return fmt.Errorf("migrate relay secret: %w", err)
				}
				delete(obj, "secret")
				obj["hasSecret"] = true
				if err := s.Write(ctx, func(tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, "UPDATE settings SET value=? WHERE key='remote_relay_config'", JSON(obj))
					return err
				}); err != nil {
					return err
				}
			}
		}
	}

	// 2. Migrate cloud accessToken / refreshToken out of settings['remote_cloud_config'].
	var cloudRaw string
	if err := s.DB.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='remote_cloud_config'").Scan(&cloudRaw); err == nil && cloudRaw != "" {
		var obj map[string]any
		if json.Unmarshal([]byte(cloudRaw), &obj) == nil {
			acc, _ := obj["accessToken"].(string)
			ref, _ := obj["refreshToken"].(string)
			if acc != "" || ref != "" {
				if err := s.Secrets.SetJSON(HostSecretNamespace, CloudTokensVaultKey, map[string]string{
					"accessToken":  acc,
					"refreshToken": ref,
				}); err != nil {
					return fmt.Errorf("migrate cloud tokens: %w", err)
				}
				delete(obj, "accessToken")
				delete(obj, "refreshToken")
				obj["hasSession"] = acc != ""
				if err := s.Write(ctx, func(tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, "UPDATE settings SET value=? WHERE key='remote_cloud_config'", JSON(obj))
					return err
				}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
