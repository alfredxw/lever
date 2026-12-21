package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"lever/internal/gitforge"
	"lever/internal/model"
	"lever/internal/plugin"
	"lever/internal/store"
)

type resolvedGitForge struct {
	Provider     string
	Kind         string
	Name         string
	Plugin       model.Plugin
	Contribution model.GitForgeContribution
	IsPlugin     bool
}

func (a *App) gitForgeCacheDir(installID string) string {
	return filepath.Join(a.Store.Dir, "git-forges", installID)
}

func builtinGitForgeMeta(provider string) (kind, name string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case gitforge.ProviderGitHub:
		return gitforge.ProviderGitHub, "GitHub", true
	case gitforge.ProviderGitLab:
		return gitforge.ProviderGitLab, "GitLab", true
	default:
		return "", "", false
	}
}

func gitForgeAllowsHost(hosts []string, host string) bool {
	for _, pattern := range hosts {
		if plugin.MatchGitForgeHost(pattern, host) {
			return true
		}
	}
	return false
}

// resolveGitForgeForHost matches host against all enabled plugin gitForges
// (preferring exact host matches over wildcards, and more specific wildcards
// over broader ones) before falling back to built-in GitHub/GitLab detection.
func (a *App) resolveGitForgeForHost(ctx context.Context, host, fallbackProvider string) (resolvedGitForge, bool) {
	host = strings.ToLower(strings.TrimSpace(host))
	if host != "" {
		plugins, err := a.Plugins(ctx)
		if err == nil {
			bestScore := 0
			var best resolvedGitForge
			for _, p := range plugins {
				if !p.Enabled || !p.Installed || p.Directory == "" || len(p.Manifest.Contributes.GitForges) == 0 {
					continue
				}
				for _, fg := range p.Manifest.Contributes.GitForges {
					if fg.Driver != plugin.GitForgeStdioDriver || fg.Command == "" {
						continue
					}
					for _, pattern := range fg.Hosts {
						if score := plugin.GitForgeHostMatchScore(pattern, host); score > bestScore {
							bestScore = score
							best = resolvedGitForge{
								Provider:     plugin.FormatGitForgeProvider(p.Manifest.ID, fg.ID),
								Kind:         plugin.GitForgeEffectiveKind(fg.Kind),
								Name:         strings.TrimSpace(fg.Name),
								Plugin:       p,
								Contribution: fg,
								IsPlugin:     true,
							}
							if best.Name == "" {
								best.Name = fg.ID
							}
						}
					}
				}
			}
			if bestScore > 0 {
				return best, true
			}
		}
	}
	if kind, name, ok := builtinGitForgeMeta(fallbackProvider); ok {
		return resolvedGitForge{
			Provider: kind,
			Kind:     kind,
			Name:     name,
		}, true
	}
	return resolvedGitForge{}, false
}

func (a *App) lookupGitForgePlugin(ctx context.Context, pluginRef string, installedOnly bool) (model.Plugin, error) {
	if installedOnly {
		p, err := store.Get[model.Plugin](ctx, a.Store.ReadDB(), `SELECT data FROM plugins
WHERE json_extract(data,'$.installed')=1 AND json_extract(data,'$.manifest.id')=? LIMIT 1`, pluginRef)
		if errors.Is(err, sql.ErrNoRows) {
			p, err = store.Get[model.Plugin](ctx, a.Store.ReadDB(), `SELECT data FROM plugins
WHERE json_extract(data,'$.installed')=1 AND id=? LIMIT 1`, pluginRef)
		}
		return p, err
	}
	p, err := store.Get[model.Plugin](ctx, a.Store.ReadDB(), `SELECT data FROM plugins
WHERE json_extract(data,'$.manifest.id')=? OR id=?
ORDER BY json_extract(data,'$.installed') DESC, rowid DESC LIMIT 1`, pluginRef, pluginRef)
	return p, err
}

func (a *App) resolveGitForgeByProvider(ctx context.Context, provider, host string, requireEnabled bool) (resolvedGitForge, error) {
	provider = strings.TrimSpace(provider)
	if kind, name, ok := builtinGitForgeMeta(provider); ok {
		return resolvedGitForge{
			Provider: kind,
			Kind:     kind,
			Name:     name,
		}, nil
	}
	pluginRef, contribID, ok := plugin.ParseGitForgeProvider(provider)
	if !ok {
		return resolvedGitForge{}, invalid("PR Watch provider must be github, gitlab, or an installed git forge plugin")
	}
	p, err := a.lookupGitForgePlugin(ctx, pluginRef, requireEnabled)
	if errors.Is(err, sql.ErrNoRows) {
		return resolvedGitForge{}, &gitforge.APIError{
			StatusCode: http.StatusConflict,
			Code:       "auth",
			Message:    fmt.Sprintf("Git forge plugin %q is not installed", pluginRef),
			Permanent:  true,
		}
	}
	if err != nil {
		return resolvedGitForge{}, err
	}
	if requireEnabled && (!p.Installed || !p.Enabled) {
		return resolvedGitForge{}, &gitforge.APIError{
			StatusCode: http.StatusConflict,
			Code:       "auth",
			Message:    fmt.Sprintf("Git forge plugin %q is disabled", p.Manifest.Name),
			Permanent:  true,
		}
	}
	idx := slices.IndexFunc(p.Manifest.Contributes.GitForges, func(item model.GitForgeContribution) bool {
		return item.ID == contribID
	})
	if idx < 0 {
		return resolvedGitForge{}, &gitforge.APIError{
			StatusCode: http.StatusNotFound,
			Code:       "not_found",
			Message:    fmt.Sprintf("Git forge contribution %q not found in plugin %q", contribID, p.Manifest.ID),
			Permanent:  true,
		}
	}
	contrib := p.Manifest.Contributes.GitForges[idx]
	if requireEnabled {
		if p.Directory == "" || contrib.Driver != plugin.GitForgeStdioDriver || contrib.Command == "" {
			return resolvedGitForge{}, &gitforge.APIError{
				StatusCode: http.StatusBadGateway,
				Code:       "response",
				Message:    fmt.Sprintf("Git forge %s is not executable", provider),
				Permanent:  true,
			}
		}
		if host != "" && !gitForgeAllowsHost(contrib.Hosts, host) {
			return resolvedGitForge{}, invalid(fmt.Sprintf("Host %q is not declared by git forge %s", host, plugin.FormatGitForgeProvider(p.Manifest.ID, contrib.ID)))
		}
	}
	name := strings.TrimSpace(contrib.Name)
	if name == "" {
		name = contrib.ID
	}
	return resolvedGitForge{
		Provider:     plugin.FormatGitForgeProvider(p.Manifest.ID, contrib.ID),
		Kind:         plugin.GitForgeEffectiveKind(contrib.Kind),
		Name:         name,
		Plugin:       p,
		Contribution: contrib,
		IsPlugin:     true,
	}, nil
}

func (a *App) gitForgeMeta(ctx context.Context, provider, fallbackKind, fallbackName string) (kind, name string) {
	if k, n, ok := builtinGitForgeMeta(provider); ok {
		return k, n
	}
	if resolved, err := a.resolveGitForgeByProvider(ctx, provider, "", false); err == nil {
		return resolved.Kind, resolved.Name
	}
	kind = strings.ToLower(strings.TrimSpace(fallbackKind))
	if kind != gitforge.ProviderGitHub && kind != gitforge.ProviderGitLab {
		if _, _, ok := plugin.ParseGitForgeProvider(provider); ok {
			kind = gitforge.ProviderGitLab
		} else {
			kind = gitforge.ProviderGitHub
		}
	}
	name = strings.TrimSpace(fallbackName)
	if name == "" {
		if _, contribID, ok := plugin.ParseGitForgeProvider(provider); ok {
			name = contribID
		} else if kind == gitforge.ProviderGitLab {
			name = "GitLab"
		} else {
			name = "GitHub"
		}
	}
	return kind, name
}

func (a *App) stdioGitForge(resolved resolvedGitForge) plugin.StdioGitForge {
	return plugin.StdioGitForge{
		PluginID:       resolved.Plugin.Manifest.ID,
		Directory:      resolved.Plugin.Directory,
		ContributionID: resolved.Contribution.ID,
		Name:           resolved.Name,
		Kind:           resolved.Kind,
		Command:        resolved.Contribution.Command,
		DataDir:        a.pluginDataDir(resolved.Plugin.ID),
		CacheDir:       a.gitForgeCacheDir(resolved.Plugin.ID),
	}
}

func (a *App) findOpenChangeRequest(ctx context.Context, provider, host, repo, branch string) (*gitforge.Status, error) {
	if _, _, ok := builtinGitForgeMeta(provider); ok {
		return a.prForgeClient().FindOpenByBranch(ctx, provider, host, repo, branch)
	}
	resolved, err := a.resolveGitForgeByProvider(ctx, provider, host, true)
	if err != nil {
		return nil, err
	}
	return a.stdioGitForge(resolved).FindOpenByBranch(ctx, host, repo, branch)
}

func (a *App) getChangeRequestStatus(ctx context.Context, ref gitforge.Ref) (*gitforge.Status, error) {
	if _, _, ok := builtinGitForgeMeta(ref.Provider); ok {
		return a.prForgeClient().GetStatus(ctx, ref)
	}
	resolved, err := a.resolveGitForgeByProvider(ctx, ref.Provider, ref.Host, true)
	if err != nil {
		return nil, err
	}
	ref.Provider = resolved.Provider
	return a.stdioGitForge(resolved).GetStatus(ctx, ref)
}

func (a *App) operateChangeRequestCheck(ctx context.Context, ref gitforge.Ref, checkRunID, operationID string) (plugin.GitForgeCheckOperationResult, error) {
	if _, _, ok := builtinGitForgeMeta(ref.Provider); ok {
		return plugin.GitForgeCheckOperationResult{}, invalid("This git forge does not support check operations")
	}
	resolved, err := a.resolveGitForgeByProvider(ctx, ref.Provider, ref.Host, true)
	if err != nil {
		return plugin.GitForgeCheckOperationResult{}, err
	}
	ref.Provider = resolved.Provider
	return a.stdioGitForge(resolved).OperateCheck(ctx, ref, checkRunID, operationID)
}
