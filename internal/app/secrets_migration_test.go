package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

func TestLegacySecretsMigrationEndToEnd(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	// Seed a database matching the prior release layout (plaintext secrets in
	// SQLite + 6 legacy plaintext files/directories).
	a1, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a1.Store.DB.ExecContext(ctx, "UPDATE remote_identity SET key=? WHERE singleton=1", []byte(priv)); err != nil {
		t.Fatal(err)
	}
	if _, err := a1.Store.DB.ExecContext(ctx,
		"INSERT OR REPLACE INTO settings(key,value) VALUES('remote_cloud_config',?)",
		`{"enabled":true,"controlPlaneUrl":"https://api.lever.wang","accountId":"acc-1","accessToken":"cloud-acc-secret","refreshToken":"cloud-ref-secret"}`,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := a1.Store.DB.ExecContext(ctx,
		"INSERT OR REPLACE INTO settings(key,value) VALUES('remote_relay_config',?)",
		`{"enabled":true,"endpoint":"https://relay.example.com","secret":"relay-shared-secret"}`,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := a1.Store.DB.ExecContext(ctx,
		`INSERT INTO automations(id,data,state,event_token) VALUES('auto-legacy',?,'active','legacy-webhook-token-123')`,
		`{"name":"Legacy Hook","prompt":"hi","trigger":{"kind":"event","batchSize":1},"destination":{"mode":"topic"}}`,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := a1.Store.DB.ExecContext(ctx,
		`INSERT OR REPLACE INTO channel_connections(kind,data) VALUES('feishu','{"bots":[{"id":"f1","secretId":"sec-feishu-1"}]}'),('plugin.slack','{"bots":[{"id":"b1","secretId":"sec-bot-1"}]}')`,
	); err != nil {
		t.Fatal(err)
	}
	if err := a1.Close(); err != nil {
		t.Fatal(err)
	}

	// Remove the secrets directory created during seeding so reopening mimics a
	// fresh upgrade from a legacy release directory.
	if err := os.RemoveAll(filepath.Join(dir, "secrets")); err != nil {
		t.Fatal(err)
	}
	writeLegacy := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeLegacy("mcp-secrets/github.json", `{"env":{"GITHUB_TOKEN":"demo-github-legacy-123"}}`)
	writeLegacy("text-generator-secrets/openai.json", `{"apiKey":"demo-openai-legacy-key"}`)
	writeLegacy("channel-secrets/sec-feishu-1", "feishu-raw-app-secret")
	writeLegacy("channel-secrets/sec-bot-1", `{"botToken":"demo-bot-legacy-token"}`)
	writeLegacy("automation-secrets/src-1", `{"password":"imap-legacy-password"}`)
	writeLegacy("plugin-source-secrets/corp.secret", "demo-plugin-legacy-token\n")
	writeLegacy("playwright-extension.token", "pw-legacy-token")

	// Re-open: all legacy secrets must migrate automatically into Store.Secrets.
	a2, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen after legacy seed: %v", err)
	}
	defer a2.Close()

	// 1. Verify remote_identity private key migrated out of SQLite.
	gotPriv, err := a2.Store.RemotePrivateKey()
	if err != nil || !bytes.Equal(gotPriv, priv) {
		t.Fatalf("RemotePrivateKey mismatch: err=%v", err)
	}
	gotPub, err := a2.Store.RemotePublicKey()
	if err != nil || !bytes.Equal(gotPub, pub) {
		t.Fatalf("RemotePublicKey mismatch: err=%v", err)
	}
	var dbKey []byte
	if err := a2.Store.ReadDB().QueryRowContext(ctx, "SELECT key FROM remote_identity WHERE singleton=1").Scan(&dbKey); err != nil {
		t.Fatal(err)
	}
	if len(dbKey) != ed25519.PublicKeySize || !bytes.Equal(dbKey, pub) {
		t.Fatalf("SQLite remote_identity.key should hold only 32B public key, got %d bytes", len(dbKey))
	}

	// 2. Verify Cloud & Relay settings scrubbed from SQLite and present in vault.
	var cloudJSON, relayJSON string
	_ = a2.Store.ReadDB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key='remote_cloud_config'").Scan(&cloudJSON)
	_ = a2.Store.ReadDB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key='remote_relay_config'").Scan(&relayJSON)
	if strings.Contains(cloudJSON, "cloud-acc-secret") || strings.Contains(cloudJSON, "cloud-ref-secret") {
		t.Fatalf("cloud tokens remained in SQLite: %s", cloudJSON)
	}
	if strings.Contains(relayJSON, "relay-shared-secret") {
		t.Fatalf("relay secret remained in SQLite: %s", relayJSON)
	}
	var cloudTok map[string]string
	if ok, err := a2.Store.Secrets.GetJSON(store.HostSecretNamespace, store.CloudTokensVaultKey, &cloudTok); err != nil || !ok || cloudTok["refreshToken"] != "cloud-ref-secret" {
		t.Fatalf("migrated cloud tokens = (%+v, %v, %v)", cloudTok, ok, err)
	}
	if rawRelay, ok, err := a2.Store.Secrets.Get(store.HostSecretNamespace, store.RelaySecretVaultKey); err != nil || !ok || string(rawRelay) != "relay-shared-secret" {
		t.Fatalf("migrated relay secret = (%q, %v, %v)", rawRelay, ok, err)
	}

	// 3. Verify all 6 file-based secrets + automation webhook token read back cleanly.
	if mcpSec, err := a2.readMCPSecrets("github"); err != nil || mcpSec.Env["GITHUB_TOKEN"] != "demo-github-legacy-123" {
		t.Fatalf("MCP secret migration failed: (%+v, %v)", mcpSec, err)
	}
	if tgKey, err := a2.readTextGenSecret("openai"); err != nil || tgKey != "demo-openai-legacy-key" {
		t.Fatalf("TextGen secret migration failed: (%q, %v)", tgKey, err)
	}
	if fSec, err := a2.readFeishuSecret("sec-feishu-1"); err != nil || fSec != "feishu-raw-app-secret" {
		t.Fatalf("Feishu secret migration failed: (%q, %v)", fSec, err)
	}
	if bSec, err := a2.readBotCredentials("sec-bot-1"); err != nil || bSec["botToken"] != "demo-bot-legacy-token" {
		t.Fatalf("Bot secret migration failed: (%+v, %v)", bSec, err)
	}
	if autoSec, err := a2.readAutomationSecrets("src-1"); err != nil || autoSec["password"] != "imap-legacy-password" {
		t.Fatalf("Automation source secret migration failed: (%+v, %v)", autoSec, err)
	}
	if tok := a2.readPluginSourceToken("corp"); tok != "demo-plugin-legacy-token" {
		t.Fatalf("Plugin source token migration failed: %q", tok)
	}
	if bTok, err := a2.browserToken(); err != nil || bTok != "pw-legacy-token" {
		t.Fatalf("Browser extension token migration failed: (%q, %v)", bTok, err)
	}
	plan, err := a2.Automation(ctx, "auto-legacy")
	if err != nil || plan.EventToken != "legacy-webhook-token-123" {
		t.Fatalf("Automation event token migration failed: (%q, %v)", plan.EventToken, err)
	}
	var dbEventToken string
	if err := a2.Store.ReadDB().QueryRowContext(ctx, "SELECT event_token FROM automations WHERE id='auto-legacy'").Scan(&dbEventToken); err != nil {
		t.Fatal(err)
	}
	if dbEventToken != automationEventTokenSentinel {
		t.Fatalf("SQLite automations.event_token = %q, want sentinel %q", dbEventToken, automationEventTokenSentinel)
	}

	// 4. Verify legacy plaintext files/directories were removed.
	for _, legacy := range []string{
		"mcp-secrets",
		"text-generator-secrets",
		"channel-secrets",
		"automation-secrets",
		"plugin-source-secrets",
		"playwright-extension.token",
	} {
		if _, err := os.Stat(filepath.Join(dir, legacy)); !os.IsNotExist(err) {
			t.Fatalf("legacy plaintext path %s still exists after migration", legacy)
		}
	}
}

func TestSweepExpiredAskSecretFilesRespectsTTLAndActiveRuns(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	oldPath, err := a.writeRunAskSecretFile("sess-idle", "expired-secret")
	if err != nil {
		t.Fatal(err)
	}
	freshPath, err := a.writeRunAskSecretFile("sess-idle", "fresh-secret")
	if err != nil {
		t.Fatal(err)
	}
	activePath, err := a.writeRunAskSecretFile("sess-active", "active-run-secret")
	if err != nil {
		t.Fatal(err)
	}

	staleTime := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(oldPath, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(activePath, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}

	// Register an active execution for sess-active so the sweeper must skip it.
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.mu.Lock()
	a.active["run-active"] = &execution{
		ctx:     runCtx,
		session: model.Session{ID: "sess-active"},
	}
	a.mu.Unlock()

	removed := a.SweepExpiredAskSecretFiles(context.Background(), 24*time.Hour)
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("expected expired idle secret file to be deleted")
	}
	if _, err := os.Stat(freshPath); err != nil {
		t.Fatalf("expected fresh secret file to be preserved: %v", err)
	}
	if _, err := os.Stat(activePath); err != nil {
		t.Fatalf("expected active-session secret file to be preserved: %v", err)
	}

	// Ensure JSON marshal import check stays used via vault file inspection.
	var meta map[string]any
	metaRaw, err := os.ReadFile(filepath.Join(dir, "secrets", "vault.meta"))
	if err != nil || json.Unmarshal(metaRaw, &meta) != nil {
		t.Fatalf("expected valid vault.meta: err=%v", err)
	}
}
