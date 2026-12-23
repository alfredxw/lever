package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"lever/internal/model"
	"lever/internal/plugin"
	"lever/internal/store"
)

const (
	pluginSourcesSettingsKey = "plugin_sources"
	pluginMarketSettingsKey  = "plugin_market_settings"
)

var defaultPluginMarketSettings = model.PluginMarketSettings{
	ChinaMirror:  false,
	SyncInterval: "6h",
}

func defaultPluginSources() []model.PluginSource {
	return []model.PluginSource{
		{
			ID:       plugin.DefaultOfficialSourceID,
			Name:     "Lever Official",
			Kind:     plugin.SourceKindOfficial,
			Spec:     plugin.DefaultOfficialIndexURL,
			Builtin:  true,
			Enabled:  true,
			AuthMode: "none",
		},
		{
			ID:       plugin.DefaultGitHubTopicSourceID,
			Name:     "GitHub Community",
			Kind:     plugin.SourceKindGitHubTopic,
			Spec:     "topic:" + plugin.DefaultGitHubTopic,
			Builtin:  true,
			Enabled:  true,
			AuthMode: "optional-token",
		},
	}
}

func normalizePluginMarketSettings(s model.PluginMarketSettings) (model.PluginMarketSettings, error) {
	if s.SyncInterval == "" {
		s.SyncInterval = defaultPluginMarketSettings.SyncInterval
	}
	switch s.SyncInterval {
	case "1h", "6h", "24h", "manual":
		return s, nil
	default:
		return model.PluginMarketSettings{}, invalid("Sync interval must be 1h, 6h, 24h, or manual")
	}
}

func pluginSourceSyncDuration(interval string) time.Duration {
	switch interval {
	case "1h":
		return time.Hour
	case "24h":
		return 24 * time.Hour
	default:
		return 6 * time.Hour
	}
}

func (a *App) pluginSourceSecretPath(id string) string {
	return filepath.Join(a.Store.Dir, "plugin-source-secrets", id+".secret")
}

func (a *App) pluginSourceCachePath(id string) string {
	return filepath.Join(a.Store.Dir, "plugin-market-cache", id+".json")
}

func (a *App) readPluginSourceToken(id string) string {
	if !safeLocalID(id) {
		return ""
	}
	b, err := os.ReadFile(a.pluginSourceSecretPath(id))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (a *App) writePluginSourceToken(id, token string) error {
	if !safeLocalID(id) {
		return invalid("Invalid plugin source ID")
	}
	p := a.pluginSourceSecretPath(id)
	token = strings.TrimSpace(token)
	if token == "" {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(token), 0600)
}

func (a *App) readPluginSourceCache(id string) ([]model.PluginCatalogItem, bool) {
	if !safeLocalID(id) {
		return nil, false
	}
	b, err := os.ReadFile(a.pluginSourceCachePath(id))
	if err != nil {
		return nil, false
	}
	var items []model.PluginCatalogItem
	if err := json.Unmarshal(b, &items); err != nil {
		return nil, false
	}
	return items, true
}

func (a *App) writePluginSourceCache(id string, items []model.PluginCatalogItem) error {
	if !safeLocalID(id) {
		return invalid("Invalid plugin source ID")
	}
	if items == nil {
		items = []model.PluginCatalogItem{}
	}
	p := a.pluginSourceCachePath(id)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(items)
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (a *App) removePluginSourceFiles(id string) {
	if !safeLocalID(id) {
		return
	}
	_ = os.Remove(a.pluginSourceSecretPath(id))
	_ = os.Remove(a.pluginSourceCachePath(id))
}

func safeLocalID(id string) bool {
	return id != "" && filepath.IsLocal(id) && !strings.ContainsAny(id, `/\`) && !strings.HasPrefix(id, ".")
}

func (a *App) loadPluginMarketSettings(ctx context.Context) (model.PluginMarketSettings, error) {
	var raw string
	err := a.Store.DB.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", pluginMarketSettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultPluginMarketSettings, nil
	}
	if err != nil {
		return defaultPluginMarketSettings, err
	}
	var parsed model.PluginMarketSettings
	if json.Unmarshal([]byte(raw), &parsed) != nil {
		return defaultPluginMarketSettings, nil
	}
	normalized, err := normalizePluginMarketSettings(parsed)
	if err != nil {
		return defaultPluginMarketSettings, nil
	}
	return normalized, nil
}

// SavePluginMarketSettings updates mirror acceleration and background catalog refresh interval.
func (a *App) SavePluginMarketSettings(ctx context.Context, input model.PluginMarketSettings) (model.PluginMarketSettings, error) {
	normalized, err := normalizePluginMarketSettings(input)
	if err != nil {
		return model.PluginMarketSettings{}, err
	}
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO settings(key,value) VALUES(?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, pluginMarketSettingsKey, store.JSON(normalized)); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "plugins"})
	})
	return normalized, err
}

func (a *App) loadPluginSources(ctx context.Context) ([]model.PluginSource, error) {
	var raw string
	err := a.Store.DB.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", pluginSourcesSettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		defaults := defaultPluginSources()
		for i := range defaults {
			if defaults[i].Kind == plugin.SourceKindOfficial {
				defaults[i].PluginCount = len(plugin.BuiltinOfficialItems(defaults[i]))
			}
		}
		return defaults, nil
	}
	if err != nil {
		return nil, err
	}
	var saved []model.PluginSource
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		return defaultPluginSources(), nil
	}
	// Ensure built-in sources are present in case a newer release introduces one.
	defaults := defaultPluginSources()
	existing := map[string]bool{}
	for i := range saved {
		existing[saved[i].ID] = true
		saved[i].HasToken = a.readPluginSourceToken(saved[i].ID) != ""
	}
	for _, def := range defaults {
		if !existing[def.ID] {
			if def.Kind == plugin.SourceKindOfficial {
				def.PluginCount = len(plugin.BuiltinOfficialItems(def))
			}
			saved = append(saved, def)
		}
	}
	return saved, nil
}

func savePluginSourcesTx(ctx context.Context, tx *sql.Tx, sources []model.PluginSource) error {
	if _, err := tx.ExecContext(ctx, `
INSERT INTO settings(key,value) VALUES(?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, pluginSourcesSettingsKey, store.JSON(sources)); err != nil {
		return err
	}
	return store.Event(tx, model.Event{Type: "plugins"})
}

func (a *App) savePluginSources(ctx context.Context, sources []model.PluginSource) error {
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		return savePluginSourcesTx(ctx, tx, sources)
	})
}

func (a *App) sourceIsDue(src model.PluginSource, settings model.PluginMarketSettings) bool {
	if !src.Enabled || settings.SyncInterval == "manual" {
		return false
	}
	a.pluginSourceSyncMu.Lock()
	lastAttempt := a.pluginSourceLastAttempt[src.ID]
	a.pluginSourceSyncMu.Unlock()
	if !lastAttempt.IsZero() && time.Since(lastAttempt) < 5*time.Minute {
		return false
	}
	if src.LastSyncedAt == "" {
		return true
	}
	last, err := time.Parse(time.RFC3339Nano, src.LastSyncedAt)
	if err != nil {
		last, err = time.Parse(time.RFC3339, src.LastSyncedAt)
		if err != nil {
			return true
		}
	}
	if src.LastError != "" {
		return true
	}
	return time.Since(last) >= pluginSourceSyncDuration(settings.SyncInterval)
}

func (a *App) triggerPluginSourceRefresh(id string) {
	a.pluginSourceSyncMu.Lock()
	if a.closed {
		a.pluginSourceSyncMu.Unlock()
		return
	}
	if _, busy := a.pluginSourceSyncing[id]; busy {
		a.pluginSourceSyncMu.Unlock()
		return
	}
	a.pluginSourceSyncing[id] = struct{}{}
	a.pluginSourceLastAttempt[id] = time.Now()
	a.wg.Add(1)
	a.pluginSourceSyncMu.Unlock()

	go func() {
		defer a.wg.Done()
		defer func() {
			a.pluginSourceSyncMu.Lock()
			delete(a.pluginSourceSyncing, id)
			a.pluginSourceSyncMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(a.ctx, 45*time.Second)
		defer cancel()
		_, _ = a.RefreshPluginSource(ctx, id)
	}()
}

// PluginMarket returns all configured sources, cached catalog items for enabled
// sources, and marketplace settings. When refresh is true, enabled sources are
// synced synchronously; otherwise stale sources refresh asynchronously.
func (a *App) PluginMarket(ctx context.Context, refresh bool) (model.PluginMarketCatalog, error) {
	settings, err := a.loadPluginMarketSettings(ctx)
	if err != nil {
		return model.PluginMarketCatalog{}, err
	}
	sources, err := a.loadPluginSources(ctx)
	if err != nil {
		return model.PluginMarketCatalog{}, err
	}

	if refresh {
		var wg sync.WaitGroup
		for _, src := range sources {
			if !src.Enabled {
				continue
			}
			wg.Add(1)
			go func(id string) {
				defer wg.Done()
				_, _ = a.RefreshPluginSource(ctx, id)
			}(src.ID)
		}
		wg.Wait()
		if updated, rerr := a.loadPluginSources(ctx); rerr == nil {
			sources = updated
		}
	} else {
		for _, src := range sources {
			if a.sourceIsDue(src, settings) {
				a.triggerPluginSourceRefresh(src.ID)
			}
		}
	}

	items := make([]model.PluginCatalogItem, 0, 16)
	for i := range sources {
		src := sources[i]
		cached, ok := a.readPluginSourceCache(src.ID)
		if !ok && src.Kind == plugin.SourceKindOfficial {
			cached = plugin.BuiltinOfficialItems(src)
		}
		sources[i].PluginCount = len(cached)
		if !src.Enabled {
			continue
		}
		for _, it := range cached {
			it.SourceID = src.ID
			it.SourceName = src.Name
			it.SourceKind = src.Kind
			items = append(items, it)
		}
	}
	return model.PluginMarketCatalog{
		Sources:  sources,
		Items:    items,
		Settings: settings,
	}, nil
}

// AddPluginSource validates a new source address, performs an initial sync to
// verify reachability and format, and persists the source and its cache.
func (a *App) AddPluginSource(ctx context.Context, input model.PluginSourceInput) (model.PluginSource, error) {
	parsed, err := plugin.ParseSourceSpec(input.Spec, input.Ref)
	if err != nil {
		return model.PluginSource{}, invalid(err.Error())
	}
	_, canonicalKey, err := plugin.ValidatePublicKey(input.PublicKey)
	if err != nil {
		return model.PluginSource{}, invalid(err.Error())
	}
	token := strings.TrimSpace(input.Token)
	if parsed.Kind == plugin.SourceKindGit && token != "" {
		return model.PluginSource{}, invalid("Git repository sources use host SSH or Git credentials rather than a bearer token")
	}

	sources, err := a.loadPluginSources(ctx)
	if err != nil {
		return model.PluginSource{}, err
	}
	for _, existing := range sources {
		if strings.EqualFold(existing.Spec, parsed.Spec) && existing.Ref == parsed.Ref {
			return model.PluginSource{}, conflict("This plugin source is already configured")
		}
	}

	authMode := parsed.AuthMode
	if parsed.Kind == plugin.SourceKindHTTPS && token != "" {
		authMode = "token"
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = parsed.DefaultName
	}

	src := model.PluginSource{
		ID:        ID(),
		Name:      name,
		Kind:      parsed.Kind,
		Spec:      parsed.Spec,
		Ref:       parsed.Ref,
		Enabled:   true,
		AuthMode:  authMode,
		HasToken:  token != "",
		PublicKey: canonicalKey,
	}

	settings, err := a.loadPluginMarketSettings(ctx)
	if err != nil {
		return model.PluginSource{}, err
	}
	res, fetchErr := plugin.FetchSource(ctx, src, token, settings)
	if fetchErr != nil {
		return model.PluginSource{}, invalid(fetchErr.Error())
	}
	if strings.TrimSpace(input.Name) == "" && res.SourceName != "" {
		src.Name = res.SourceName
	}
	src.SignedState = res.SignedState
	src.LastSyncedAt = now()
	src.PluginCount = len(res.Items)
	for i := range res.Items {
		res.Items[i].SourceID = src.ID
		res.Items[i].SourceName = src.Name
		res.Items[i].SourceKind = src.Kind
	}

	if err := a.writePluginSourceToken(src.ID, token); err != nil {
		return model.PluginSource{}, err
	}
	if err := a.writePluginSourceCache(src.ID, res.Items); err != nil {
		a.removePluginSourceFiles(src.ID)
		return model.PluginSource{}, err
	}

	a.pluginSourceMu.Lock()
	defer a.pluginSourceMu.Unlock()
	sources, err = a.loadPluginSources(ctx)
	if err != nil {
		a.removePluginSourceFiles(src.ID)
		return model.PluginSource{}, err
	}
	for _, existing := range sources {
		if strings.EqualFold(existing.Spec, src.Spec) && existing.Ref == src.Ref {
			a.removePluginSourceFiles(src.ID)
			return model.PluginSource{}, conflict("This plugin source is already configured")
		}
	}
	sources = append(sources, src)
	if err := a.savePluginSources(ctx, sources); err != nil {
		a.removePluginSourceFiles(src.ID)
		return model.PluginSource{}, err
	}
	return src, nil
}

// UpdatePluginSource updates name, enabled flag, git ref, write-only token, or public key.
func (a *App) UpdatePluginSource(ctx context.Context, id string, input model.PluginSourceUpdateInput) (model.PluginSource, error) {
	a.pluginSourceMu.Lock()
	sources, err := a.loadPluginSources(ctx)
	if err != nil {
		a.pluginSourceMu.Unlock()
		return model.PluginSource{}, err
	}
	idx := slices.IndexFunc(sources, func(s model.PluginSource) bool { return s.ID == id })
	if idx < 0 {
		a.pluginSourceMu.Unlock()
		return model.PluginSource{}, notFound("Plugin source not found")
	}
	src := sources[idx]
	needsRefresh := false

	if input.Name != nil {
		trimmed := strings.TrimSpace(*input.Name)
		if trimmed == "" {
			a.pluginSourceMu.Unlock()
			return model.PluginSource{}, invalid("Plugin source name cannot be empty")
		}
		src.Name = trimmed
	}
	if input.Enabled != nil {
		if !src.Enabled && *input.Enabled && src.LastSyncedAt == "" {
			needsRefresh = true
		}
		src.Enabled = *input.Enabled
	}
	if input.Ref != nil && src.Kind == plugin.SourceKindGit {
		nextRef := strings.TrimSpace(*input.Ref)
		if _, err := plugin.GitSource(src.Spec, nextRef, ""); err != nil {
			a.pluginSourceMu.Unlock()
			return model.PluginSource{}, invalid(err.Error())
		}
		if nextRef != src.Ref {
			src.Ref = nextRef
			needsRefresh = true
		}
	}
	if input.PublicKey != nil && src.Kind == plugin.SourceKindHTTPS {
		_, canonicalKey, err := plugin.ValidatePublicKey(*input.PublicKey)
		if err != nil {
			a.pluginSourceMu.Unlock()
			return model.PluginSource{}, invalid(err.Error())
		}
		if canonicalKey != src.PublicKey {
			src.PublicKey = canonicalKey
			needsRefresh = true
		}
	}
	if input.Token != nil {
		if src.Kind == plugin.SourceKindGit {
			a.pluginSourceMu.Unlock()
			return model.PluginSource{}, invalid("Git repository sources use host SSH or Git credentials")
		}
		token := strings.TrimSpace(*input.Token)
		if err := a.writePluginSourceToken(src.ID, token); err != nil {
			a.pluginSourceMu.Unlock()
			return model.PluginSource{}, err
		}
		src.HasToken = token != ""
		if src.Kind == plugin.SourceKindHTTPS {
			if src.HasToken {
				src.AuthMode = "token"
			} else {
				src.AuthMode = "none"
			}
		}
		needsRefresh = true
	}

	sources[idx] = src
	err = a.savePluginSources(ctx, sources)
	a.pluginSourceMu.Unlock()
	if err != nil {
		return model.PluginSource{}, err
	}
	if needsRefresh && src.Enabled {
		if refreshed, rerr := a.RefreshPluginSource(ctx, src.ID); rerr == nil {
			return refreshed, nil
		}
	}
	return src, nil
}

// RefreshPluginSource fetches the latest catalog for one plugin source.
// On network, rate-limit, auth, or signature error, previously cached items are kept.
func (a *App) RefreshPluginSource(ctx context.Context, id string) (model.PluginSource, error) {
	sources, err := a.loadPluginSources(ctx)
	if err != nil {
		return model.PluginSource{}, err
	}
	idx := slices.IndexFunc(sources, func(s model.PluginSource) bool { return s.ID == id })
	if idx < 0 {
		return model.PluginSource{}, notFound("Plugin source not found")
	}
	src := sources[idx]
	settings, err := a.loadPluginMarketSettings(ctx)
	if err != nil {
		return model.PluginSource{}, err
	}
	token := a.readPluginSourceToken(src.ID)
	res, fetchErr := plugin.FetchSource(ctx, src, token, settings)

	a.pluginSourceMu.Lock()
	defer a.pluginSourceMu.Unlock()

	sources, err = a.loadPluginSources(ctx)
	if err != nil {
		return model.PluginSource{}, err
	}
	idx = slices.IndexFunc(sources, func(s model.PluginSource) bool { return s.ID == id })
	if idx < 0 {
		return model.PluginSource{}, notFound("Plugin source not found")
	}
	src = sources[idx]

	if fetchErr != nil {
		var sfe *plugin.SourceFetchError
		if errors.As(fetchErr, &sfe) {
			src.ErrorKind = sfe.Kind
			src.LastError = sfe.Error()
		} else {
			src.ErrorKind = "network"
			src.LastError = fetchErr.Error()
		}
		if res.SignedState == "invalid" {
			src.SignedState = "invalid"
		}
		a.pluginSourceSyncMu.Lock()
		a.pluginSourceLastAttempt[src.ID] = time.Now()
		a.pluginSourceSyncMu.Unlock()
		sources[idx] = src
		_ = a.savePluginSources(ctx, sources)
		return src, nil
	}

	for i := range res.Items {
		res.Items[i].SourceID = src.ID
		res.Items[i].SourceName = src.Name
		res.Items[i].SourceKind = src.Kind
	}
	if err := a.writePluginSourceCache(src.ID, res.Items); err != nil {
		return model.PluginSource{}, err
	}
	src.LastSyncedAt = now()
	src.LastError = ""
	src.ErrorKind = ""
	src.SignedState = res.SignedState
	src.PluginCount = len(res.Items)
	sources[idx] = src
	if err := a.savePluginSources(ctx, sources); err != nil {
		return model.PluginSource{}, err
	}
	return src, nil
}

// DeletePluginSource removes a user-added plugin source and its cached metadata.
// Already installed plugins remain installed and continue working independently.
func (a *App) DeletePluginSource(ctx context.Context, id string) error {
	a.pluginSourceMu.Lock()
	defer a.pluginSourceMu.Unlock()
	sources, err := a.loadPluginSources(ctx)
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(sources, func(s model.PluginSource) bool { return s.ID == id })
	if idx < 0 {
		return notFound("Plugin source not found")
	}
	if sources[idx].Builtin {
		return conflict("Built-in plugin sources cannot be removed; disable them instead")
	}
	sources = slices.Delete(sources, idx, idx+1)
	if err := a.savePluginSources(ctx, sources); err != nil {
		return err
	}
	a.removePluginSourceFiles(id)
	return nil
}

func (a *App) pollDuePluginSources(ctx context.Context) {
	settings, err := a.loadPluginMarketSettings(ctx)
	if err != nil || settings.SyncInterval == "manual" {
		return
	}
	sources, err := a.loadPluginSources(ctx)
	if err != nil {
		return
	}
	for _, src := range sources {
		if ctx.Err() != nil {
			return
		}
		if a.sourceIsDue(src, settings) {
			_, _ = a.RefreshPluginSource(ctx, src.ID)
		}
	}
}
