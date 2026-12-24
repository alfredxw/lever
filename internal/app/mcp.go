package app

import (
	"context"
	"crypto/subtle"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"lever/internal/model"
	"lever/internal/provider"
)

func (a *App) sessionMCPToken(sessionID string) string {
	if sessionID == "" {
		return ID()
	}
	a.mcpSessionMu.Lock()
	defer a.mcpSessionMu.Unlock()
	if a.mcpSessionTokens == nil {
		a.mcpSessionTokens = map[string]string{}
	}
	if tok := a.mcpSessionTokens[sessionID]; tok != "" {
		return tok
	}
	tok := ID()
	a.mcpSessionTokens[sessionID] = tok
	return tok
}

func (a *App) lookupSessionMCPToken(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	a.mcpSessionMu.Lock()
	tok := a.mcpSessionTokens[sessionID]
	a.mcpSessionMu.Unlock()
	return tok
}

func (a *App) revokeSessionMCPToken(sessionID string) {
	a.mcpSessionMu.Lock()
	if sessionID == "" {
		a.mcpSessionTokens = nil
		a.mcpElicitationGrants = nil
	} else {
		delete(a.mcpSessionTokens, sessionID)
		delete(a.mcpElicitationGrants, sessionID)
	}
	a.mcpSessionMu.Unlock()
}

func (a *App) hasMCPElicitationGrant(sessionID, grantKey string) bool {
	if sessionID == "" || grantKey == "" {
		return false
	}
	a.mcpSessionMu.Lock()
	ok := a.mcpElicitationGrants[sessionID][grantKey]
	a.mcpSessionMu.Unlock()
	return ok
}

func (a *App) grantMCPElicitationSession(sessionID, grantKey string) {
	if sessionID == "" || grantKey == "" {
		return
	}
	a.mcpSessionMu.Lock()
	if a.mcpElicitationGrants == nil {
		a.mcpElicitationGrants = map[string]map[string]bool{}
	}
	if a.mcpElicitationGrants[sessionID] == nil {
		a.mcpElicitationGrants[sessionID] = map[string]bool{}
	}
	a.mcpElicitationGrants[sessionID][grantKey] = true
	a.mcpSessionMu.Unlock()
}

func (a *App) activeExecutionByToken(authHeader string) *execution {
	return a.executionWithToken(authHeader, false)
}

func (a *App) executionWithToken(authHeader string, tools bool) *execution {
	if authHeader == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range a.active {
		if e.ctx.Err() != nil {
			continue
		}
		token := e.token
		if !tools && e.contextToken != "" {
			token = e.contextToken
		}
		if token != "" && subtle.ConstantTimeCompare([]byte(authHeader), []byte("Bearer "+token)) == 1 {
			return e
		}
		if tools && e.session.ID != "" {
			if sessTok := a.lookupSessionMCPToken(e.session.ID); sessTok != "" && subtle.ConstantTimeCompare([]byte(authHeader), []byte("Bearer "+sessTok)) == 1 {
				return e
			}
		}
	}
	return nil
}

// isReadOnlyRun reports whether a run must be prevented from mutating Lever
// state through MCP write tools. It checks both explicit run-level write tool
// locks (e.g. AI triage runs) and normalized runtime permission modes such as
// Codex "read_only" and Claude Code / ACP "plan".
func (a *App) isReadOnlyRun(ctx context.Context, config model.Provider, scope model.Scope, run model.Run) bool {
	if run.DisableWriteTools || run.Selection.Permission == "read_only" {
		return true
	}
	var catalog *model.Catalog
	if a != nil && a.Store != nil {
		catalog, _ = cachedCatalogForProvider(ctx, a.Store.ReadDB(), config, scope)
	}
	return provider.DelegationPermissionMode(config, catalog, run.Selection.Permission) == "read_only"
}

func (a *App) isReadOnlyExecutionLocked(ctx context.Context, owner *execution) bool {
	if owner == nil {
		return true
	}
	return a.isReadOnlyRun(ctx, owner.provider, owner.session.Scope, owner.run)
}

func (a *App) MCP(w http.ResponseWriter, r *http.Request) {
	owner := a.executionWithToken(r.Header.Get("Authorization"), true)
	if owner == nil || !provider.ConfiguredCapabilities(owner.provider).MCP {
		http.Error(w, "Invalid or expired execution capability", http.StatusUnauthorized)
		return
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "lever", Version: "0.7.0"}, nil)
	// Keep the MCP tool surface session-stable across turns so prompt caches
	// stay intact and resident runtimes never observe drifted tool lists.
	// Only delegation tools stay on built-in MCP; browser/computer control runs
	// through managed MCP servers and other Agent capabilities use `lever` CLI.
	if owner.managedSubagent != nil {
		a.addSubagentTool(server, owner)
	}
	if owner.canDelegate() {
		a.addDelegationTools(server, owner)
	}
	mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true}).ServeHTTP(w, r)
}

// MCPServerGateway serves a single Lever-managed external MCP server over
// loopback Streamable HTTP (/mcp/s/{id}), keeping all upstream credentials and
// stdio child processes inside the Lever Host process.
func (a *App) MCPServerGateway(w http.ResponseWriter, r *http.Request) {
	owner := a.executionWithToken(r.Header.Get("Authorization"), true)
	if owner == nil || !provider.ConfiguredCapabilities(owner.provider).MCP {
		http.Error(w, "Invalid or expired execution capability", http.StatusUnauthorized)
		return
	}
	if a.mcpGateway == nil {
		http.Error(w, "MCP gateway unavailable", http.StatusServiceUnavailable)
		return
	}
	a.mcpGateway.serveHTTP(w, r, owner, r.PathValue("id"))
}

// MCPHubGateway serves the stateless progressive-disclosure MCP hub (/mcp/hub)
// exposing search_tools, call_readonly_tool, and call_tool across the execution's
// deferred managed MCP servers.
func (a *App) MCPHubGateway(w http.ResponseWriter, r *http.Request) {
	owner := a.executionWithToken(r.Header.Get("Authorization"), true)
	if owner == nil || !provider.ConfiguredCapabilities(owner.provider).MCP {
		http.Error(w, "Invalid or expired execution capability", http.StatusUnauthorized)
		return
	}
	if a.mcpGateway == nil {
		http.Error(w, "MCP gateway unavailable", http.StatusServiceUnavailable)
		return
	}
	a.mcpGateway.serveHubHTTP(w, r, owner)
}
