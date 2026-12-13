package app

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"lever/internal/model"
	"lever/internal/plugin"
	"lever/internal/store"
)

const (
	maxPluginStorageKeyBytes   = 256
	maxPluginStorageValueBytes = 256 << 10
	maxPluginStorageKeys       = 1000
	maxConcurrentViewActions   = 4
)

func (a *App) pluginDataDir(installID string) string {
	return filepath.Join(a.Store.Dir, "plugin-data", installID)
}

func (a *App) pluginViewCacheDir(installID string) string {
	return filepath.Join(a.Store.Dir, "plugin-view-cache", installID)
}

func (a *App) PluginView(ctx context.Context, installID, viewID string) (model.Plugin, model.ViewContribution, error) {
	p, err := installedPlugin(ctx, a.Store.ReadDB(), installID)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Plugin{}, model.ViewContribution{}, notFound("Plugin is not installed")
	}
	if err != nil {
		return model.Plugin{}, model.ViewContribution{}, err
	}
	if !p.Enabled {
		return model.Plugin{}, model.ViewContribution{}, conflict("Plugin is disabled")
	}
	idx := slices.IndexFunc(p.Manifest.Contributes.Views, func(v model.ViewContribution) bool {
		return v.ID == viewID
	})
	if idx < 0 {
		return model.Plugin{}, model.ViewContribution{}, notFound("Plugin view not found")
	}
	return p, p.Manifest.Contributes.Views[idx], nil
}

func (a *App) PluginViewIconSVG(ctx context.Context, installID, viewID string) (string, error) {
	p, err := installedPlugin(ctx, a.Store.ReadDB(), installID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", notFound("Plugin is not installed")
	}
	if err != nil {
		return "", err
	}
	idx := slices.IndexFunc(p.Manifest.Contributes.Views, func(v model.ViewContribution) bool {
		return v.ID == viewID
	})
	if idx < 0 {
		return "", notFound("Plugin view not found")
	}
	view := p.Manifest.Contributes.Views[idx]
	isFile, err := plugin.ValidateViewIcon(view.Icon)
	if err != nil || !isFile {
		return "", notFound("View does not use a custom SVG icon")
	}
	return plugin.ReadViewIconSVG(p.Directory, view.Icon)
}

func (a *App) acquireViewActionSlot(ctx context.Context, installID string) (func(), error) {
	a.mu.Lock()
	sem := a.viewActionSem[installID]
	if sem == nil {
		sem = make(chan struct{}, maxConcurrentViewActions)
		a.viewActionSem[installID] = sem
	}
	a.mu.Unlock()
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (a *App) InvokePluginViewAction(ctx context.Context, installID, viewID, action string, req model.PluginViewActionRequest) (model.PluginViewActionResponse, error) {
	p, view, err := a.PluginView(ctx, installID, viewID)
	if err != nil {
		return model.PluginViewActionResponse{}, err
	}
	if view.Backend == nil || view.Backend.Driver != plugin.ViewBackendActionDriver {
		return model.PluginViewActionResponse{}, invalid("This view does not declare an action-stdio-v1 backend")
	}
	viewCtx := &model.PluginViewContext{Surface: view.Surface}
	if req.Context != nil {
		viewCtx.AgentID = strings.TrimSpace(req.Context.AgentID)
		viewCtx.ChatID = strings.TrimSpace(req.Context.ChatID)
		viewCtx.SessionID = strings.TrimSpace(req.Context.SessionID)
	}
	if viewCtx.AgentID != "" {
		agent, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", viewCtx.AgentID)
		if err == nil {
			paths := make([]string, 0, len(agent.Profile.Roots))
			for _, root := range agent.Profile.Roots {
				if root.Path != "" {
					paths = append(paths, root.Path)
				}
			}
			viewCtx.ScopePaths = paths
		} else {
			viewCtx.AgentID = ""
		}
	}
	req.Context = viewCtx

	release, err := a.acquireViewActionSlot(ctx, installID)
	if err != nil {
		return model.PluginViewActionResponse{}, err
	}
	defer release()

	runner := plugin.StdioViewAction{
		Directory: p.Directory,
		PluginID:  p.Manifest.ID,
		InstallID: p.ID,
		ViewID:    view.ID,
		Command:   view.Backend.Command,
		DataDir:   a.pluginDataDir(p.ID),
		CacheDir:  a.pluginViewCacheDir(p.ID),
		Timeout:   time.Duration(view.Backend.TimeoutSeconds) * time.Second,
	}
	return runner.Invoke(ctx, action, req)
}

func pluginAllowsStorage(p model.Plugin) bool {
	for _, view := range p.Manifest.Contributes.Views {
		if slices.Contains(view.Permissions, "storage:plugin") {
			return true
		}
	}
	return false
}

func (a *App) requirePluginStorage(ctx context.Context, installID string) error {
	p, err := installedPlugin(ctx, a.Store.ReadDB(), installID)
	if errors.Is(err, sql.ErrNoRows) {
		return notFound("Plugin is not installed")
	}
	if err != nil {
		return err
	}
	if !p.Enabled {
		return conflict("Plugin is disabled")
	}
	if !pluginAllowsStorage(p) {
		return &Error{Status: 403, Message: "Plugin does not declare the storage:plugin permission"}
	}
	return nil
}

func validateStorageKey(key string) error {
	if key == "" || len(key) > maxPluginStorageKeyBytes || strings.ContainsRune(key, '\x00') {
		return invalid("Storage key must be 1–256 bytes without null characters")
	}
	return nil
}

func (a *App) PluginStorageList(ctx context.Context, installID, prefix string) ([]model.PluginStorageEntry, error) {
	if err := a.requirePluginStorage(ctx, installID); err != nil {
		return nil, err
	}
	var rows *sql.Rows
	var err error
	if prefix == "" {
		rows, err = a.Store.ReadDB().QueryContext(ctx, "SELECT key, value, updated_at FROM plugin_kv WHERE plugin_id=? ORDER BY key", installID)
	} else {
		rows, err = a.Store.ReadDB().QueryContext(ctx, "SELECT key, value, updated_at FROM plugin_kv WHERE plugin_id=? AND substr(key,1,?)=? ORDER BY key", installID, len(prefix), prefix)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []model.PluginStorageEntry{}
	for rows.Next() {
		var entry model.PluginStorageEntry
		if err := rows.Scan(&entry.Key, &entry.Value, &entry.UpdatedAt); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func (a *App) PluginStorageGet(ctx context.Context, installID, key string) (*model.PluginStorageEntry, error) {
	if err := a.requirePluginStorage(ctx, installID); err != nil {
		return nil, err
	}
	if err := validateStorageKey(key); err != nil {
		return nil, err
	}
	var entry model.PluginStorageEntry
	err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT key, value, updated_at FROM plugin_kv WHERE plugin_id=? AND key=?", installID, key).Scan(&entry.Key, &entry.Value, &entry.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &entry, nil
}

func (a *App) PluginStorageSet(ctx context.Context, installID, key, value string) (model.PluginStorageEntry, error) {
	if err := a.requirePluginStorage(ctx, installID); err != nil {
		return model.PluginStorageEntry{}, err
	}
	if err := validateStorageKey(key); err != nil {
		return model.PluginStorageEntry{}, err
	}
	if len(value) > maxPluginStorageValueBytes {
		return model.PluginStorageEntry{}, invalid("Storage value exceeds 256 KiB")
	}
	updatedAt := time.Now().UnixMilli()
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM plugin_kv WHERE plugin_id=? AND key=?)", installID, key).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			var count int
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM plugin_kv WHERE plugin_id=?", installID).Scan(&count); err != nil {
				return err
			}
			if count >= maxPluginStorageKeys {
				return conflict("Plugin storage reached the maximum of 1000 keys")
			}
		}
		_, err := tx.ExecContext(ctx, `
INSERT INTO plugin_kv(plugin_id,key,value,updated_at) VALUES(?,?,?,?)
ON CONFLICT(plugin_id,key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
			installID, key, value, updatedAt)
		return err
	})
	if err != nil {
		return model.PluginStorageEntry{}, err
	}
	return model.PluginStorageEntry{Key: key, Value: value, UpdatedAt: updatedAt}, nil
}

func (a *App) PluginStorageDelete(ctx context.Context, installID, key string) error {
	if err := a.requirePluginStorage(ctx, installID); err != nil {
		return err
	}
	if err := validateStorageKey(key); err != nil {
		return err
	}
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM plugin_kv WHERE plugin_id=? AND key=?", installID, key)
		return err
	})
}

func (a *App) ClearPluginStorage(ctx context.Context, installID string) error {
	if _, err := installedPlugin(ctx, a.Store.ReadDB(), installID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return notFound("Plugin is not installed")
		}
		return err
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM plugin_kv WHERE plugin_id=?", installID)
		return err
	}); err != nil {
		return err
	}
	return errors.Join(
		os.RemoveAll(a.pluginDataDir(installID)),
		os.RemoveAll(a.pluginViewCacheDir(installID)),
	)
}
