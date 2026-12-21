package app

import (
	"bytes"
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
	"lever/internal/plugin/builtin"
	"lever/internal/plugin/builtin/larkx"
	"lever/internal/store"
)

const (
	defaultResourceReferenceLimit = 25
	maxResourceReferenceLimit     = 50
	resourceQueryTimeout          = 10 * time.Second
)

func (a *App) registerBuiltinChannelAdapters() {
	resolve := a.resolveLarkxArchive
	a.eventAdapters[[2]string{larkx.PluginID, larkx.EventSourceContributionID}] = larkx.EventSource{Resolve: resolve}
	a.resourceAdapters[[2]string{larkx.PluginID, larkx.ResourceSourceContributionID}] = larkx.ResourceSource{Resolve: resolve}
	a.botChannels.mu.Lock()
	for id, drv := range builtin.BotChannelDrivers() {
		a.botChannels.drivers[id] = drv
	}
	for id, guide := range builtin.BotChannelSetupGuides() {
		a.botChannels.setupGuides[id] = guide
	}
	for id, svg := range builtin.BotChannelIcons() {
		a.botChannels.icons[id] = svg
	}
	a.botChannels.mu.Unlock()
}

func (a *App) resolveLarkxArchive(ctx context.Context) (larkx.ArchiveTarget, error) {
	p, err := store.Get[model.Plugin](ctx, a.Store.ReadDB(), `SELECT data FROM plugins
WHERE json_extract(data,'$.installed')=1 AND json_extract(data,'$.builtin')=1
  AND json_extract(data,'$.manifest.id')=? LIMIT 1`, larkx.PluginID)
	if errors.Is(err, sql.ErrNoRows) {
		return larkx.ArchiveTarget{PluginID: larkx.PluginID}, nil
	}
	if err != nil {
		return larkx.ArchiveTarget{}, err
	}
	if !p.Enabled {
		return larkx.ArchiveTarget{PluginID: p.ID}, nil
	}
	config, err := store.Get[personalConfig](ctx, a.Store.ReadDB(), "SELECT data FROM channel_connections WHERE kind=?", p.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return larkx.ArchiveTarget{PluginID: p.ID}, nil
	}
	if err != nil {
		return larkx.ArchiveTarget{}, err
	}
	signedIn := config.Account != "" && config.Session != ""
	archiveDir := ""
	if signedIn {
		archiveDir = a.personalArchiveDir(p.ID, config.Session)
	}
	archiveCfg := config.effectiveArchiveSettings()
	return larkx.ArchiveTarget{
		PluginID:   p.ID,
		ArchiveDir: archiveDir,
		SignedIn:   signedIn,
		Enabled:    archiveCfg.Enabled,
	}, nil
}

func (a *App) resourceSourceCacheDir(pluginID string) string {
	return filepath.Join(a.Store.Dir, "resource-sources", pluginID)
}

func (a *App) lookupResourcePlugin(ctx context.Context, pluginRef string) (model.Plugin, error) {
	p, err := store.Get[model.Plugin](ctx, a.Store.ReadDB(), "SELECT data FROM plugins WHERE id=? AND json_extract(data,'$.installed')=1", pluginRef)
	if errors.Is(err, sql.ErrNoRows) {
		p, err = store.Get[model.Plugin](ctx, a.Store.ReadDB(), `SELECT data FROM plugins
WHERE json_extract(data,'$.installed')=1 AND json_extract(data,'$.builtin')=1
  AND json_extract(data,'$.manifest.id')=? LIMIT 1`, pluginRef)
	}
	return p, err
}

func (a *App) resourceSourceAdapter(p model.Plugin, contributionID string) (plugin.ResourceSourceAdapter, model.ResourceSourceContribution, bool) {
	index := slices.IndexFunc(p.Manifest.Contributes.ResourceSources, func(item model.ResourceSourceContribution) bool {
		return item.ID == contributionID
	})
	if index < 0 {
		return nil, model.ResourceSourceContribution{}, false
	}
	item := p.Manifest.Contributes.ResourceSources[index]
	if adapter := a.resourceAdapters[[2]string{p.ID, contributionID}]; adapter != nil {
		return adapter, item, true
	}
	if p.Builtin {
		if adapter := a.resourceAdapters[[2]string{p.Manifest.ID, contributionID}]; adapter != nil {
			return adapter, item, true
		}
		return nil, item, false
	}
	if p.Directory == "" || item.Driver != plugin.ResourceSourceStdioDriver || item.Command == "" {
		return nil, item, false
	}
	return plugin.StdioResourceSource{
		PluginID:       p.ID,
		Directory:      p.Directory,
		ContributionID: item.ID,
		Command:        item.Command,
		DataDir:        a.pluginDataDir(p.ID),
		CacheDir:       a.resourceSourceCacheDir(p.ID),
	}, item, true
}

// ResourceSources lists all installed, enabled plugin resource sources and their readiness.
func (a *App) ResourceSources(ctx context.Context) ([]model.ResourceSourceInfo, error) {
	plugins, err := a.Plugins(ctx)
	if err != nil {
		return nil, err
	}
	out := []model.ResourceSourceInfo{}
	for _, p := range plugins {
		if !p.Enabled || len(p.Manifest.Contributes.ResourceSources) == 0 {
			continue
		}
		for _, item := range p.Manifest.Contributes.ResourceSources {
			adapter, _, ok := a.resourceSourceAdapter(p, item.ID)
			if !ok {
				continue
			}
			callCtx, cancel := context.WithTimeout(ctx, resourceQueryTimeout)
			ready, reason, stats := adapter.Info(callCtx)
			cancel()
			groupLabel := item.GroupLabel
			if groupLabel == "" {
				groupLabel = item.Name
			}
			out = append(out, model.ResourceSourceInfo{
				ID:             plugin.FormatResourceSourceID(p.ID, item.ID),
				PluginID:       p.ID,
				ContributionID: item.ID,
				Name:           item.Name,
				Description:    item.Description,
				GroupLabel:     groupLabel,
				Ready:          ready,
				Reason:         reason,
				Stats:          stats,
			})
		}
	}
	return out, nil
}

// QueryResourceSource executes a bounded read-only query against an enabled plugin resource source.
func (a *App) QueryResourceSource(ctx context.Context, in model.ResourceQueryInput) (model.ResourceQueryResult, error) {
	pluginRef, contribID, ok := plugin.ParseResourceSourceID(in.Source)
	if !ok {
		return model.ResourceQueryResult{}, invalid("Choose a valid resource source (<pluginId>/<sourceId>)")
	}
	p, err := a.lookupResourcePlugin(ctx, pluginRef)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !p.Enabled) {
		return model.ResourceQueryResult{}, invalid("Resource source plugin is unavailable or disabled")
	}
	if err != nil {
		return model.ResourceQueryResult{}, err
	}
	adapter, _, found := a.resourceSourceAdapter(p, contribID)
	if !found {
		return model.ResourceQueryResult{}, invalid("Unknown resource source: " + in.Source)
	}
	callCtx, cancel := context.WithTimeout(ctx, resourceQueryTimeout)
	defer cancel()
	res, err := adapter.Query(callCtx, in)
	if err != nil {
		return model.ResourceQueryResult{}, invalid(err.Error())
	}
	if res.Items == nil {
		res.Items = []model.ResourceItem{}
	}
	return res, nil
}

// ReadResourceDocument reads one resource item from an enabled plugin resource source.
func (a *App) ReadResourceDocument(ctx context.Context, in model.ResourceReadInput) (model.ResourceDocument, error) {
	pluginRef, contribID, itemID, ok := plugin.ParseResourceID(in.ID)
	if !ok {
		return model.ResourceDocument{}, invalid("Invalid resource reference ID")
	}
	p, err := a.lookupResourcePlugin(ctx, pluginRef)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !p.Enabled) {
		return model.ResourceDocument{}, invalid("Referenced resource plugin is unavailable or disabled")
	}
	if err != nil {
		return model.ResourceDocument{}, err
	}
	adapter, _, found := a.resourceSourceAdapter(p, contribID)
	if !found {
		return model.ResourceDocument{}, invalid("Referenced resource source is unavailable")
	}
	callCtx, cancel := context.WithTimeout(ctx, resourceQueryTimeout)
	defer cancel()
	doc, err := adapter.Read(callCtx, itemID, in.Offset, in.Limit)
	if errors.Is(err, sql.ErrNoRows) {
		return model.ResourceDocument{}, invalid("The referenced resource is unavailable")
	}
	if err != nil {
		return model.ResourceDocument{}, invalid(err.Error())
	}
	return doc, nil
}

// ResourceReferences collects grouped composer @ reference candidates from enabled plugin resource sources.
func (a *App) ResourceReferences(ctx context.Context, query string, limit int) ([]model.ResourceReferenceGroup, error) {
	if limit <= 0 {
		limit = defaultResourceReferenceLimit
	}
	if limit > maxResourceReferenceLimit {
		limit = maxResourceReferenceLimit
	}
	plugins, err := a.Plugins(ctx)
	if err != nil {
		return nil, err
	}
	groups := []model.ResourceReferenceGroup{}
	for _, p := range plugins {
		if !p.Enabled || len(p.Manifest.Contributes.ResourceSources) == 0 {
			continue
		}
		for _, item := range p.Manifest.Contributes.ResourceSources {
			adapter, _, ok := a.resourceSourceAdapter(p, item.ID)
			if !ok {
				continue
			}
			callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			res, qErr := adapter.Query(callCtx, model.ResourceQueryInput{
				Source: plugin.FormatResourceSourceID(p.ID, item.ID),
				Query:  strings.TrimSpace(query),
				Limit:  limit,
			})
			cancel()
			if qErr != nil || len(res.Items) == 0 {
				continue
			}
			refs := make([]model.Reference, 0, len(res.Items))
			for _, hit := range res.Items {
				refs = append(refs, model.Reference{
					Kind:        "externalContext",
					ID:          hit.ID,
					Name:        referenceTitle(hit.Title),
					Description: referenceTitle(hit.Description),
				})
			}
			label := item.GroupLabel
			if label == "" {
				label = item.Name
			}
			groups = append(groups, model.ResourceReferenceGroup{
				Source: plugin.FormatResourceSourceID(p.ID, item.ID),
				Label:  label,
				References: refs,
			})
		}
	}
	return groups, nil
}

func (a *App) validateExternalReferences(ctx context.Context, refs []model.Reference) error {
	for _, ref := range refs {
		if ref.Kind != "externalContext" {
			continue
		}
		if _, err := a.ReadResourceDocument(ctx, model.ResourceReadInput{ID: ref.ID, Limit: 64}); err != nil {
			return err
		}
	}
	return nil
}

// ensurePluginSkillPaths resolves skill directories contributed by enabled plugins.
func (a *App) ensurePluginSkillPaths(ctx context.Context) ([]string, error) {
	plugins, err := a.Plugins(ctx)
	if err != nil {
		return nil, err
	}
	baseDir := filepath.Join(a.Store.Dir, "tools", "plugin-skills")
	var paths []string
	for _, p := range plugins {
		if !p.Enabled || len(p.Manifest.Contributes.ResourceSources) == 0 {
			continue
		}
		for _, item := range p.Manifest.Contributes.ResourceSources {
			if item.Skill == "" {
				continue
			}
			if isBuiltinLarkx(p) {
				data, sErr := larkx.SkillMarkdown()
				if sErr != nil {
					continue
				}
				dir := filepath.Join(baseDir, larkx.SkillName)
				if writeSkillFileIfChanged(dir, data) == nil {
					if resolved, rErr := filepath.EvalSymlinks(dir); rErr == nil {
						dir = resolved
					}
					paths = append(paths, dir)
				}
				continue
			}
			if p.Directory != "" {
				if dir, sErr := plugin.PackageSkillDir(p.Directory, item.Skill); sErr == nil {
					paths = append(paths, dir)
				}
			}
		}
	}
	return paths, nil
}

func writeSkillFileIfChanged(dir string, data []byte) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	target := filepath.Join(dir, model.SkillEntry)
	if existing, err := os.ReadFile(target); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	tmp, err := os.CreateTemp(dir, ".skill-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0644); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// Scoped execution CLI wrappers for `lever resources`.
func (a *App) ResourceSourcesCLI(ctx context.Context, authHeader string) ([]model.ResourceSourceInfo, error) {
	if authHeader != "" && a.activeExecutionByToken(authHeader) == nil {
		return nil, &Error{Status: 401, Message: "Invalid or expired execution capability"}
	}
	return a.ResourceSources(ctx)
}

func (a *App) QueryResourceSourceCLI(ctx context.Context, authHeader string, in model.ResourceQueryInput) (model.ResourceQueryResult, error) {
	if authHeader != "" && a.activeExecutionByToken(authHeader) == nil {
		return model.ResourceQueryResult{}, &Error{Status: 401, Message: "Invalid or expired execution capability"}
	}
	return a.QueryResourceSource(ctx, in)
}

func (a *App) ReadResourceDocumentCLI(ctx context.Context, authHeader string, in model.ResourceReadInput) (model.ResourceDocument, error) {
	if authHeader != "" && a.activeExecutionByToken(authHeader) == nil {
		return model.ResourceDocument{}, &Error{Status: 401, Message: "Invalid or expired execution capability"}
	}
	return a.ReadResourceDocument(ctx, in)
}
