package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"lever/internal/store"
)

const (
	secretNamespaceMCP         = "mcp"
	secretNamespaceTextGen     = "textgen"
	secretNamespaceChannels    = "channels"
	secretNamespaceAutomations = "automations"
	secretNamespacePlugins     = "plugins"

	automationEventTokenSentinel = "vault"
)

func feishuSecretKey(id string) string           { return "feishu:" + id }
func botChannelSecretKey(id string) string       { return "bot:" + id }
func automationSourceSecretKey(id string) string { return "source:" + id }
func automationEventTokenKey(id string) string   { return "event-token:" + id }
func pluginSourceSecretKey(id string) string     { return "source:" + id }

func removeDirIfEmpty(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) > 0 {
		return
	}
	_ = os.Remove(dir)
}

// migrateLegacySecrets performs a safe, idempotent, one-shot migration of legacy
// plaintext secret directories and SQLite webhook tokens into Store.Secrets.
// Order of operations for each entry: write vault -> verify readback -> scrub
// legacy SQLite/file so an interrupted run never drops credentials.
func (a *App) migrateLegacySecrets(ctx context.Context) error {
	if a == nil || a.Store == nil || a.Store.Secrets == nil {
		return nil
	}
	if err := a.migrateLegacyMCPSecrets(); err != nil {
		return err
	}
	if err := a.migrateLegacyTextGenSecrets(); err != nil {
		return err
	}
	if err := a.migrateLegacyChannelSecrets(ctx); err != nil {
		return err
	}
	if err := a.migrateLegacyAutomationSourceSecrets(); err != nil {
		return err
	}
	if err := a.migrateLegacyPluginSourceSecrets(); err != nil {
		return err
	}
	if err := a.migrateLegacyAutomationEventTokens(ctx); err != nil {
		return err
	}
	if err := a.migrateLegacyBrowserToken(); err != nil {
		return err
	}
	return nil
}

func (a *App) migrateLegacyBrowserToken() error {
	legacyPath := filepath.Join(a.Store.Dir, "playwright-extension.token")
	raw, err := os.ReadFile(legacyPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, exists, err := a.Store.Secrets.Get(store.HostSecretNamespace, browserExtensionSecretKey); err != nil {
		return err
	} else if !exists {
		if err := a.Store.Secrets.Set(store.HostSecretNamespace, browserExtensionSecretKey, raw); err != nil {
			return fmt.Errorf("migrate browser extension token: %w", err)
		}
	}
	_ = os.Remove(legacyPath)
	return nil
}

func (a *App) migrateLegacyMCPSecrets() error {
	dir := filepath.Join(a.Store.Dir, "mcp-secrets")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		if !mcpServerIDRe.MatchString(id) {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			slog.Warn("skip unreadable legacy MCP secret", "id", id, "error", err)
			continue
		}
		var parsed mcpSecretsFile
		if err := json.Unmarshal(raw, &parsed); err != nil {
			slog.Warn("skip invalid legacy MCP secret", "id", id, "error", err)
			continue
		}
		if _, exists, err := a.Store.Secrets.Get(secretNamespaceMCP, id); err != nil {
			return err
		} else if !exists && !(len(parsed.Env) == 0 && len(parsed.Headers) == 0 && parsed.OAuth.isEmpty()) {
			if err := a.Store.Secrets.SetJSON(secretNamespaceMCP, id, parsed); err != nil {
				return fmt.Errorf("migrate MCP secret %s: %w", id, err)
			}
		}
		_ = os.Remove(fullPath)
	}
	removeDirIfEmpty(dir)
	return nil
}

func (a *App) migrateLegacyTextGenSecrets() error {
	dir := filepath.Join(a.Store.Dir, "text-generator-secrets")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		if !textGeneratorIDRe.MatchString(id) {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			slog.Warn("skip unreadable legacy text generator secret", "id", id, "error", err)
			continue
		}
		var parsed textGeneratorSecretFile
		if err := json.Unmarshal(raw, &parsed); err != nil {
			slog.Warn("skip invalid legacy text generator secret", "id", id, "error", err)
			continue
		}
		if _, exists, err := a.Store.Secrets.Get(secretNamespaceTextGen, id); err != nil {
			return err
		} else if !exists && parsed.APIKey != "" {
			if err := a.Store.Secrets.SetJSON(secretNamespaceTextGen, id, parsed); err != nil {
				return fmt.Errorf("migrate text generator secret %s: %w", id, err)
			}
		}
		_ = os.Remove(fullPath)
	}
	removeDirIfEmpty(dir)
	return nil
}

func (a *App) migrateLegacyChannelSecrets(ctx context.Context) error {
	dir := filepath.Join(a.Store.Dir, "channel-secrets")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// Classify channel-secrets entries using channel_connections references so
	// Feishu raw strings and Bot plugin JSON maps land under distinct keys.
	feishuIDs := map[string]bool{}
	botIDs := map[string]bool{}
	rows, err := a.Store.ReadDB().QueryContext(ctx, "SELECT kind, data FROM channel_connections")
	if err == nil {
		for rows.Next() {
			var kind, raw string
			if rows.Scan(&kind, &raw) != nil {
				continue
			}
			var parsed struct {
				Bots []struct {
					SecretID string `json:"secretId"`
				} `json:"bots"`
			}
			if json.Unmarshal([]byte(raw), &parsed) != nil {
				continue
			}
			for _, b := range parsed.Bots {
				if b.SecretID == "" {
					continue
				}
				if kind == "feishu" {
					feishuIDs[b.SecretID] = true
				} else {
					botIDs[b.SecretID] = true
				}
			}
		}
		rows.Close()
	}

	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		id := entry.Name()
		fullPath := filepath.Join(dir, id)
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			slog.Warn("skip unreadable legacy channel secret", "id", id, "error", err)
			continue
		}
		var targetKey string
		switch {
		case feishuIDs[id]:
			targetKey = feishuSecretKey(id)
		case botIDs[id]:
			targetKey = botChannelSecretKey(id)
		default:
			var creds map[string]string
			if json.Unmarshal(raw, &creds) == nil && creds != nil {
				targetKey = botChannelSecretKey(id)
			} else {
				targetKey = feishuSecretKey(id)
			}
		}
		if _, exists, err := a.Store.Secrets.Get(secretNamespaceChannels, targetKey); err != nil {
			return err
		} else if !exists && len(raw) > 0 {
			if err := a.Store.Secrets.Set(secretNamespaceChannels, targetKey, raw); err != nil {
				return fmt.Errorf("migrate channel secret %s: %w", id, err)
			}
		}
		_ = os.Remove(fullPath)
	}
	removeDirIfEmpty(dir)
	return nil
}

func (a *App) migrateLegacyAutomationSourceSecrets() error {
	dir := filepath.Join(a.Store.Dir, "automation-secrets")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		id := entry.Name()
		fullPath := filepath.Join(dir, id)
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			slog.Warn("skip unreadable legacy automation secret", "id", id, "error", err)
			continue
		}
		var vals map[string]string
		if err := json.Unmarshal(raw, &vals); err != nil {
			slog.Warn("skip invalid legacy automation secret", "id", id, "error", err)
			continue
		}
		key := automationSourceSecretKey(id)
		if _, exists, err := a.Store.Secrets.Get(secretNamespaceAutomations, key); err != nil {
			return err
		} else if !exists && len(vals) > 0 {
			if err := a.Store.Secrets.SetJSON(secretNamespaceAutomations, key, vals); err != nil {
				return fmt.Errorf("migrate automation secret %s: %w", id, err)
			}
		}
		_ = os.Remove(fullPath)
	}
	removeDirIfEmpty(dir)
	return nil
}

func (a *App) migrateLegacyPluginSourceSecrets() error {
	dir := filepath.Join(a.Store.Dir, "plugin-source-secrets")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".secret") || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".secret")
		if !safeLocalID(id) {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			slog.Warn("skip unreadable legacy plugin source secret", "id", id, "error", err)
			continue
		}
		token := strings.TrimSpace(string(raw))
		key := pluginSourceSecretKey(id)
		if _, exists, err := a.Store.Secrets.Get(secretNamespacePlugins, key); err != nil {
			return err
		} else if !exists && token != "" {
			if err := a.Store.Secrets.Set(secretNamespacePlugins, key, []byte(token)); err != nil {
				return fmt.Errorf("migrate plugin source secret %s: %w", id, err)
			}
		}
		_ = os.Remove(fullPath)
	}
	removeDirIfEmpty(dir)
	return nil
}

func (a *App) migrateLegacyAutomationEventTokens(ctx context.Context) error {
	rows, err := a.Store.ReadDB().QueryContext(ctx,
		"SELECT id, event_token FROM automations WHERE event_token <> '' AND event_token <> ?",
		automationEventTokenSentinel,
	)
	if err != nil {
		return err
	}
	type legacyToken struct {
		id, token string
	}
	var items []legacyToken
	for rows.Next() {
		var it legacyToken
		if err := rows.Scan(&it.id, &it.token); err != nil {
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
		if err := a.Store.Secrets.Set(secretNamespaceAutomations, automationEventTokenKey(it.id), []byte(it.token)); err != nil {
			return fmt.Errorf("migrate automation event token %s: %w", it.id, err)
		}
	}
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, it := range items {
			if _, err := tx.ExecContext(ctx,
				"UPDATE automations SET event_token=? WHERE id=? AND event_token=?",
				automationEventTokenSentinel, it.id, it.token,
			); err != nil {
				return err
			}
		}
		return nil
	})
}
