package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
)

const (
	maxManagedMCPServers        = 64
	maxProfileMCPServers        = 32
	maxMCPServerArgs            = 64
	maxMCPServerEntries         = 64
	maxMCPProbeToolsStored      = 200
	mcpProbeTimeout             = 20 * time.Second
	mcpProbeToolDescMaxRune     = 240
	mcpProbeErrMaxRune          = 400
	playwrightExtensionTokenEnv = "PLAYWRIGHT_MCP_EXTENSION_TOKEN"
)

var (
	mcpServerIDRe           = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	mcpEnvKeyRe             = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	mcpHeaderRe             = regexp.MustCompile(`^[!#$%&'*+\-.^_` + "`" + `|~0-9A-Za-z]{1,128}$`)
	playwrightTokenAssignRe = regexp.MustCompile(`(?i)^(?:(?:export|set)\s+|\$env:)?PLAYWRIGHT_MCP_EXTENSION_TOKEN\s*=\s*(.*)$`)
	playwrightTokenJSONRe   = regexp.MustCompile(`(?i)^["']?PLAYWRIGHT_MCP_EXTENSION_TOKEN["']?\s*:\s*(.*)$`)
)

func unwrapMatchingQuotes(s string) string {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

func normalizePlaywrightExtensionToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if m := playwrightTokenAssignRe.FindStringSubmatch(trimmed); m != nil {
		val := strings.TrimSpace(m[1])
		val = strings.TrimSpace(strings.TrimSuffix(val, ";"))
		return unwrapMatchingQuotes(val)
	}
	if m := playwrightTokenJSONRe.FindStringSubmatch(trimmed); m != nil {
		val := strings.TrimSpace(m[1])
		val = strings.TrimSpace(strings.TrimSuffix(val, ","))
		return unwrapMatchingQuotes(val)
	}
	return unwrapMatchingQuotes(trimmed)
}

type mcpSecretsFile struct {
	Env     map[string]string     `json:"env,omitempty"`
	Headers map[string]string     `json:"headers,omitempty"`
	OAuth   *StoredMCPOAuthTokens `json:"oauth,omitempty"`
}

func normalizeAgentScope(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case model.AgentScopeAll:
		return model.AgentScopeAll, nil
	case model.AgentScopeSelected:
		return model.AgentScopeSelected, nil
	default:
		return "", invalid("agentScope must be 'all' or 'selected'")
	}
}

func (a *App) mcpSecretsDir() string {
	return filepath.Join(a.Store.Dir, "mcp-secrets")
}

func (a *App) mcpSecretPath(id string) string {
	return filepath.Join(a.mcpSecretsDir(), id+".json")
}

func (a *App) readMCPSecrets(id string) (mcpSecretsFile, error) {
	if !mcpServerIDRe.MatchString(id) {
		return mcpSecretsFile{}, invalid("Invalid MCP server ID")
	}
	raw, err := os.ReadFile(a.mcpSecretPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return mcpSecretsFile{}, nil
	}
	if err != nil {
		return mcpSecretsFile{}, err
	}
	var out mcpSecretsFile
	if err := json.Unmarshal(raw, &out); err != nil {
		return mcpSecretsFile{}, err
	}
	return out, nil
}

func (a *App) writeMCPSecrets(id string, secrets mcpSecretsFile) error {
	if !mcpServerIDRe.MatchString(id) {
		return invalid("Invalid MCP server ID")
	}
	if len(secrets.Env) == 0 && len(secrets.Headers) == 0 && secrets.OAuth.isEmpty() {
		a.removeMCPSecrets(id)
		return nil
	}
	data, err := json.Marshal(secrets)
	if err != nil {
		return err
	}
	return writePrivateSecret(a.mcpSecretPath(id), data)
}

func writePrivateSecret(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".mcp-secret-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0600); err != nil {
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
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func (a *App) removeMCPSecrets(id string) {
	if !mcpServerIDRe.MatchString(id) {
		return
	}
	_ = os.Remove(a.mcpSecretPath(id))
}

func normalizeMCPServerID(raw string) (string, error) {
	id := strings.ToLower(strings.TrimSpace(raw))
	if !mcpServerIDRe.MatchString(id) {
		return "", invalid("MCP server ID must start with a lowercase letter or digit and use only a-z, 0-9, -, _ (up to 64 characters)")
	}
	if id == "lever" || id == model.MCPHubServerID {
		return "", invalid(fmt.Sprintf("%q is reserved for Lever's built-in MCP server", id))
	}
	return id, nil
}

func normalizeProfileMCPServers(ids []string) ([]string, error) {
	if len(ids) > maxProfileMCPServers {
		return nil, invalid(fmt.Sprintf("Select at most %d MCP servers per Agent", maxProfileMCPServers))
	}
	if len(ids) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		id, err := normalizeMCPServerID(raw)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, nil
}

func normalizeMCPMap(input map[string]string, isHeader bool) (map[string]string, error) {
	if len(input) == 0 {
		return nil, nil
	}
	if len(input) > maxMCPServerEntries {
		return nil, invalid(fmt.Sprintf("At most %d entries are allowed", maxMCPServerEntries))
	}
	out := make(map[string]string, len(input))
	for rawKey, val := range input {
		key := strings.TrimSpace(rawKey)
		if isHeader {
			if !mcpHeaderRe.MatchString(key) {
				return nil, invalid(fmt.Sprintf("Invalid HTTP header name %q", rawKey))
			}
		} else {
			if !mcpEnvKeyRe.MatchString(key) {
				return nil, invalid(fmt.Sprintf("Invalid environment variable name %q", rawKey))
			}
		}
		if len(val) > 16384 {
			return nil, invalid(fmt.Sprintf("Invalid value for %q", key))
		}
		if !isHeader && key == playwrightExtensionTokenEnv && val != "" {
			val = normalizePlaywrightExtensionToken(val)
			if val == "" {
				return nil, invalid(fmt.Sprintf("Invalid value for %q", key))
			}
		}
		if strings.ContainsAny(val, "\x00\r\n") {
			return nil, invalid(fmt.Sprintf("Invalid value for %q", key))
		}
		out[key] = val
	}
	return out, nil
}

func mergeMCPSecretMap(prior, incoming, plain map[string]string, clearSet map[string]bool, isHeader bool) (map[string]string, []string, error) {
	merged := make(map[string]string, len(prior)+len(incoming))
	for k, v := range prior {
		if clearSet[k] || v == "" {
			continue
		}
		if _, isPlain := plain[k]; isPlain {
			continue
		}
		merged[k] = v
	}
	for rawKey, val := range incoming {
		key := strings.TrimSpace(rawKey)
		if isHeader {
			if !mcpHeaderRe.MatchString(key) {
				return nil, nil, invalid(fmt.Sprintf("Invalid HTTP header name %q", rawKey))
			}
		} else {
			if !mcpEnvKeyRe.MatchString(key) {
				return nil, nil, invalid(fmt.Sprintf("Invalid environment variable name %q", rawKey))
			}
		}
		if len(val) > 16384 {
			return nil, nil, invalid(fmt.Sprintf("Invalid secret value for %q", key))
		}
		if !isHeader && key == playwrightExtensionTokenEnv && val != "" {
			val = normalizePlaywrightExtensionToken(val)
			if val == "" {
				return nil, nil, invalid(fmt.Sprintf("Invalid secret value for %q", key))
			}
		}
		if strings.ContainsAny(val, "\x00\r\n") {
			return nil, nil, invalid(fmt.Sprintf("Invalid secret value for %q", key))
		}
		if val == "" {
			// Empty value preserves prior secret unless listed in clearSecrets.
			continue
		}
		delete(plain, key)
		merged[key] = val
	}
	if len(plain)+len(merged) > maxMCPServerEntries {
		return nil, nil, invalid(fmt.Sprintf("At most %d total entries are allowed", maxMCPServerEntries))
	}
	if len(merged) == 0 {
		return nil, nil, nil
	}
	keys := slices.Sorted(maps.Keys(merged))
	return merged, keys, nil
}

func normalizeMCPIsolation(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case model.MCPIsolationShared:
		return model.MCPIsolationShared, nil
	case model.MCPIsolationWorkspace:
		return model.MCPIsolationWorkspace, nil
	default:
		return "", invalid("isolation must be 'shared' or 'workspace'")
	}
}

func normalizeMCPAuthMode(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case model.MCPAuthModeNone:
		return model.MCPAuthModeNone, nil
	case model.MCPAuthModeHeaders:
		return model.MCPAuthModeHeaders, nil
	case model.MCPAuthModeOAuth:
		return model.MCPAuthModeOAuth, nil
	default:
		return "", invalid("authMode must be 'none', 'headers', or 'oauth'")
	}
}

func normalizeMCPToolLoading(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case model.MCPToolLoadingAuto:
		return model.MCPToolLoadingAuto, nil
	case model.MCPToolLoadingDirect:
		return model.MCPToolLoadingDirect, nil
	case model.MCPToolLoadingOnDemand:
		return model.MCPToolLoadingOnDemand, nil
	default:
		return "", invalid("toolLoading must be 'auto', 'direct', or 'on_demand'")
	}
}

func effectiveMCPToolLoading(srv model.MCPServer) string {
	switch srv.ToolLoading {
	case model.MCPToolLoadingDirect:
		return model.MCPToolLoadingDirect
	case model.MCPToolLoadingOnDemand:
		return model.MCPToolLoadingOnDemand
	default:
		return model.MCPToolLoadingAuto
	}
}

func normalizeMCPDisabledTools(items []string) ([]string, error) {
	if len(items) == 0 {
		return nil, nil
	}
	if len(items) > maxMCPProbeToolsStored {
		return nil, invalid(fmt.Sprintf("At most %d disabled tools are allowed", maxMCPProbeToolsStored))
	}
	out := make([]string, 0, len(items))
	for _, raw := range items {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if len(name) > 128 || strings.ContainsAny(name, "\x00\r\n") {
			return nil, invalid(fmt.Sprintf("Invalid disabled tool name %q", raw))
		}
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	slices.Sort(out)
	return out, nil
}

func sameURLOrigin(a, b string) bool {
	ua, err1 := url.Parse(strings.TrimSpace(a))
	ub, err2 := url.Parse(strings.TrimSpace(b))
	if err1 != nil || err2 != nil || ua.Scheme == "" || ua.Host == "" || ub.Scheme == "" || ub.Host == "" {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

func prepareMCPServer(input model.MCPServerInput, prior *model.MCPServer, priorSecrets mcpSecretsFile) (model.MCPServer, mcpSecretsFile, bool, bool, error) {
	id, err := normalizeMCPServerID(input.ID)
	if err != nil {
		return model.MCPServer{}, mcpSecretsFile{}, false, false, err
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsAny(name, "\x00\r\n") {
		return model.MCPServer{}, mcpSecretsFile{}, false, false, invalid("MCP server name is required (up to 100 characters)")
	}
	description := strings.TrimSpace(input.Description)
	if utf8.RuneCountInString(description) > 240 || strings.ContainsAny(description, "\x00\r\n") {
		return model.MCPServer{}, mcpSecretsFile{}, false, false, invalid("MCP server description must be at most 240 characters on one line")
	}
	transport := strings.ToLower(strings.TrimSpace(input.Transport))
	if transport != "stdio" && transport != "http" && transport != "sse" {
		return model.MCPServer{}, mcpSecretsFile{}, false, false, invalid("Transport must be stdio, http, or sse")
	}
	scope, err := normalizeAgentScope(input.AgentScope)
	if err != nil {
		return model.MCPServer{}, mcpSecretsFile{}, false, false, err
	}
	if scope == "" {
		if prior != nil {
			scope = effectiveMCPServerAgentScope(*prior)
		} else {
			scope = model.AgentScopeSelected
		}
	}
	toolLoading, err := normalizeMCPToolLoading(input.ToolLoading)
	if err != nil {
		return model.MCPServer{}, mcpSecretsFile{}, false, false, err
	}
	if toolLoading == "" {
		if prior != nil {
			toolLoading = effectiveMCPToolLoading(*prior)
		} else {
			toolLoading = model.MCPToolLoadingAuto
		}
	}
	isolation, err := normalizeMCPIsolation(input.Isolation)
	if err != nil {
		return model.MCPServer{}, mcpSecretsFile{}, false, false, err
	}
	authMode, err := normalizeMCPAuthMode(input.AuthMode)
	if err != nil {
		return model.MCPServer{}, mcpSecretsFile{}, false, false, err
	}
	disabledTools, err := normalizeMCPDisabledTools(input.DisabledTools)
	if err != nil {
		return model.MCPServer{}, mcpSecretsFile{}, false, false, err
	}

	clearSet := make(map[string]bool, len(input.ClearSecrets))
	for _, k := range input.ClearSecrets {
		if trimmed := strings.TrimSpace(k); trimmed != "" {
			clearSet[trimmed] = true
		}
	}

	ts := now()
	srv := model.MCPServer{
		ID:            id,
		Name:          name,
		Description:   description,
		Transport:     transport,
		Enabled:       input.Enabled,
		AgentScope:    scope,
		ToolLoading:   toolLoading,
		DisabledTools: disabledTools,
		CreatedAt:     ts,
		UpdatedAt:     ts,
	}
	var secrets mcpSecretsFile
	if transport == "stdio" {
		cmd := strings.TrimSpace(input.Command)
		if cmd == "" || len(cmd) > 4096 || strings.ContainsAny(cmd, "\x00\r\n") {
			return srv, secrets, false, false, invalid("Executable command is required for stdio MCP servers")
		}
		if len(input.Args) > maxMCPServerArgs {
			return srv, secrets, false, false, invalid(fmt.Sprintf("At most %d arguments are allowed", maxMCPServerArgs))
		}
		args := make([]string, 0, len(input.Args))
		for _, arg := range input.Args {
			if len(arg) > 4096 || strings.ContainsRune(arg, '\x00') {
				return srv, secrets, false, false, invalid("Invalid MCP server argument")
			}
			args = append(args, arg)
		}
		plain, err := normalizeMCPMap(input.Env, false)
		if err != nil {
			return srv, secrets, false, false, err
		}
		secEnv, secKeys, err := mergeMCPSecretMap(priorSecrets.Env, input.SecretEnv, plain, clearSet, false)
		if err != nil {
			return srv, secrets, false, false, err
		}
		if len(plain) == 0 {
			plain = nil
		}
		if isolation == "" && prior != nil && prior.Transport == "stdio" {
			isolation = prior.Isolation
		}
		if isolation == model.MCPIsolationShared {
			isolation = ""
		}
		srv.Command = cmd
		srv.Args = args
		srv.Env = plain
		srv.SecretEnvKeys = secKeys
		srv.Isolation = isolation
		secrets.Env = secEnv
	} else {
		rawURL := strings.TrimSpace(input.URL)
		if rawURL == "" || len(rawURL) > 4096 || strings.ContainsAny(rawURL, "\x00\r\n") {
			return srv, secrets, false, false, invalid("Endpoint URL is required for HTTP/SSE MCP servers")
		}
		parsed, err := url.Parse(rawURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
			return srv, secrets, false, false, invalid("Endpoint URL must be an http:// or https:// address without embedded credentials")
		}
		plain, err := normalizeMCPMap(input.Headers, true)
		if err != nil {
			return srv, secrets, false, false, err
		}
		secHeaders, secKeys, err := mergeMCPSecretMap(priorSecrets.Headers, input.SecretHeaders, plain, clearSet, true)
		if err != nil {
			return srv, secrets, false, false, err
		}
		if len(plain) == 0 {
			plain = nil
		}
		oauthCfg, err := parseOAuthConfigInput(input.OAuth)
		if err != nil {
			return srv, secrets, false, false, err
		}
		if !clearSet["oauth"] && priorSecrets.OAuth != nil && (prior == nil || sameURLOrigin(prior.URL, rawURL)) {
			copied := *priorSecrets.OAuth
			copied.Scopes = slices.Clone(priorSecrets.OAuth.Scopes)
			secrets.OAuth = &copied
		}
		if authMode == "" && prior != nil && prior.Transport != "stdio" && prior.AuthMode == model.MCPAuthModeOAuth && len(input.SecretHeaders) == 0 && len(plain) == 0 && !clearSet["oauth"] {
			authMode = model.MCPAuthModeOAuth
		}
		srv.URL = rawURL
		srv.Headers = plain
		srv.SecretHeaderKeys = secKeys
		srv.AuthMode = authMode
		srv.OAuth = oauthCfg
		secrets.Headers = secHeaders
	}

	connectionChanged := true
	surfaceChanged := true
	if prior != nil {
		srv.CreatedAt = prior.CreatedAt
		surfaceChanged = prior.Transport != srv.Transport ||
			prior.Command != srv.Command ||
			!slices.Equal(prior.Args, srv.Args) ||
			prior.URL != srv.URL ||
			!slices.Equal(prior.DisabledTools, srv.DisabledTools) ||
			prior.Enabled != srv.Enabled ||
			effectiveMCPServerAgentScope(*prior) != effectiveMCPServerAgentScope(srv) ||
			effectiveMCPToolLoading(*prior) != effectiveMCPToolLoading(srv)
		connectionChanged = prior.Transport != srv.Transport ||
			prior.Command != srv.Command ||
			!slices.Equal(prior.Args, srv.Args) ||
			!maps.Equal(prior.Env, srv.Env) ||
			!maps.Equal(priorSecrets.Env, secrets.Env) ||
			prior.Isolation != srv.Isolation ||
			prior.URL != srv.URL ||
			!maps.Equal(prior.Headers, srv.Headers) ||
			!maps.Equal(priorSecrets.Headers, secrets.Headers) ||
			effectiveMCPAuthMode(*prior, priorSecrets) != effectiveMCPAuthMode(srv, secrets) ||
			!oauthConfigEqual(prior.OAuth, srv.OAuth)
		if !connectionChanged {
			srv.Probe = prior.Probe
		}
	}
	return srv, secrets, connectionChanged, surfaceChanged, nil
}

func effectiveMCPServerAgentScope(srv model.MCPServer) string {
	if srv.AgentScope == model.AgentScopeAll {
		return model.AgentScopeAll
	}
	return model.AgentScopeSelected
}

func (a *App) decorateMCPServer(srv model.MCPServer) model.MCPServer {
	srv.AgentScope = effectiveMCPServerAgentScope(srv)
	srv.ToolLoading = effectiveMCPToolLoading(srv)
	if srv.Transport == "stdio" && srv.Isolation == "" {
		srv.Isolation = model.MCPIsolationShared
	}
	secrets, secretErr := a.readMCPSecrets(srv.ID)
	srv.CuaCLIPreferred = secretErr == nil && len(secrets.Env) == 0 && prefersCuaCLI(srv)
	srv.AuthMode = effectiveMCPAuthMode(srv, secrets)
	srv.AuthStatus = computeMCPAuthStatus(srv, secrets)
	srv.SchemaCached = a.hasMCPToolCache(srv)
	if a.mcpGateway != nil {
		srv.RuntimeStatus, srv.RuntimeError = a.mcpGateway.statusFor(srv.ID)
	}
	return srv
}

// MCPServers lists all Lever-managed MCP server definitions (without secrets).
func (a *App) MCPServers(ctx context.Context) ([]model.MCPServer, error) {
	items, err := store.List[model.MCPServer](ctx, a.Store.ReadDB(), "SELECT data FROM mcp_servers ORDER BY rowid")
	if err != nil {
		return nil, err
	}
	if items == nil {
		return []model.MCPServer{}, nil
	}
	for i := range items {
		items[i] = a.decorateMCPServer(items[i])
	}
	return items, nil
}

func (a *App) evictAgentsForMCPServer(ctx context.Context, serverID, oldScope, newScope string, wasEnabled, isEnabled bool, knownAffected []string) {
	if !wasEnabled && !isEnabled {
		return
	}
	if oldScope == model.AgentScopeAll || newScope == model.AgentScopeAll {
		a.evictRuntimeSessionsAsync(provider.EvictFilter{All: true})
		return
	}
	if len(knownAffected) > 0 {
		for _, agentID := range knownAffected {
			a.evictRuntimeSessionsAsync(provider.EvictFilter{AgentID: agentID})
		}
		return
	}
	agents, err := store.List[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents")
	if err != nil {
		a.evictRuntimeSessionsAsync(provider.EvictFilter{All: true})
		return
	}
	for _, ag := range agents {
		if slices.Contains(ag.Profile.MCPServers, serverID) {
			a.evictRuntimeSessionsAsync(provider.EvictFilter{AgentID: ag.ID})
		}
	}
}

// CreateMCPServer registers a new Lever-managed MCP server.
func (a *App) CreateMCPServer(ctx context.Context, input model.MCPServerInput) (model.MCPServer, error) {
	srv, needsCuaRestart, err := a.saveMCPServer(ctx, input, true)
	if err == nil && needsCuaRestart {
		a.stopCuaDaemon(ctx)
	}
	return srv, err
}

// UpdateMCPServer updates an existing Lever-managed MCP server.
func (a *App) UpdateMCPServer(ctx context.Context, id string, input model.MCPServerInput) (model.MCPServer, error) {
	normID, err := normalizeMCPServerID(id)
	if err != nil {
		return model.MCPServer{}, err
	}
	if input.ID != "" {
		inID, err := normalizeMCPServerID(input.ID)
		if err != nil {
			return model.MCPServer{}, err
		}
		if inID != normID {
			return model.MCPServer{}, invalid("MCP server ID cannot be changed")
		}
	}
	input.ID = normID
	srv, needsCuaRestart, err := a.saveMCPServer(ctx, input, false)
	if err == nil && needsCuaRestart {
		a.stopCuaDaemon(ctx)
	}
	return srv, err
}

func (a *App) saveMCPServer(ctx context.Context, input model.MCPServerInput, creating bool) (model.MCPServer, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	normID, err := normalizeMCPServerID(input.ID)
	if err != nil {
		return model.MCPServer{}, false, err
	}
	input.ID = normID

	var prior *model.MCPServer
	var priorSecrets mcpSecretsFile
	existing, err := store.Get[model.MCPServer](ctx, a.Store.DB, "SELECT data FROM mcp_servers WHERE id=?", normID)
	if err == nil {
		if creating {
			return model.MCPServer{}, false, conflict(fmt.Sprintf("MCP server %q already exists", normID))
		}
		prior = &existing
		priorSecrets, err = a.readMCPSecrets(normID)
		if err != nil {
			return model.MCPServer{}, false, err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return model.MCPServer{}, false, err
	} else if !creating {
		return model.MCPServer{}, false, err
	}

	if creating {
		var count int
		if err := a.Store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM mcp_servers").Scan(&count); err != nil {
			return model.MCPServer{}, false, err
		}
		if count >= maxManagedMCPServers {
			return model.MCPServer{}, false, invalid(fmt.Sprintf("At most %d managed MCP servers are allowed", maxManagedMCPServers))
		}
	}

	srv, secrets, connectionChanged, surfaceChanged, err := prepareMCPServer(input, prior, priorSecrets)
	if err != nil {
		return model.MCPServer{}, false, err
	}
	if err := a.writeMCPSecrets(normID, secrets); err != nil {
		return model.MCPServer{}, false, err
	}
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO mcp_servers(id,data) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data", srv.ID, store.JSON(srv)); err != nil {
			return err
		}
		if err := pauseBrowserCLI(tx, srv); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "mcp-servers"})
	})
	if err != nil {
		if prior == nil {
			a.removeMCPSecrets(normID)
		} else {
			_ = a.writeMCPSecrets(normID, priorSecrets)
		}
		return model.MCPServer{}, false, err
	}
	if connectionChanged || (prior != nil && !srv.Enabled) {
		a.mcpGateway.InvalidateServer(normID)
	}
	if connectionChanged {
		a.removeMCPToolCache(normID)
	}
	oldScope := ""
	wasEnabled := false
	if prior != nil {
		oldScope = effectiveMCPServerAgentScope(*prior)
		wasEnabled = prior.Enabled
	}
	if (creating && srv.Enabled) || surfaceChanged {
		a.evictAgentsForMCPServer(ctx, normID, oldScope, effectiveMCPServerAgentScope(srv), wasEnabled, srv.Enabled, nil)
	}
	needsCuaRestart := false
	if srv.ID == cuaDriverMCPID {
		prevGrant := prior != nil && cuaHasExistingProfileGrant(prior.Args)
		nextGrant := cuaHasExistingProfileGrant(srv.Args)
		needsCuaRestart = prevGrant != nextGrant
	}
	return a.decorateMCPServer(srv), needsCuaRestart, nil
}

// SetMCPServerEnabled toggles a Lever-managed MCP server globally.
func (a *App) SetMCPServerEnabled(ctx context.Context, id string, enabled bool) (model.MCPServer, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	normID, err := normalizeMCPServerID(id)
	if err != nil {
		return model.MCPServer{}, err
	}
	var srv model.MCPServer
	var changed bool
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		srv, err = store.Get[model.MCPServer](ctx, tx, "SELECT data FROM mcp_servers WHERE id=?", normID)
		if err != nil {
			return err
		}
		if srv.Enabled == enabled {
			return nil
		}
		srv.Enabled = enabled
		srv.AgentScope = effectiveMCPServerAgentScope(srv)
		srv.UpdatedAt = now()
		changed = true
		if _, err := tx.ExecContext(ctx, "UPDATE mcp_servers SET data=? WHERE id=?", store.JSON(srv), normID); err != nil {
			return err
		}
		if err := pauseBrowserCLI(tx, srv); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "mcp-servers"})
	})
	if err == nil && changed {
		if !enabled {
			a.mcpGateway.InvalidateServer(normID)
		}
		scope := effectiveMCPServerAgentScope(srv)
		a.evictAgentsForMCPServer(ctx, normID, scope, scope, !enabled, enabled, nil)
	}
	return a.decorateMCPServer(srv), err
}

// SetMCPServerAgentScope switches whether a managed MCP server applies to all
// Agents (including newly created ones) or only explicitly selected Agents.
func (a *App) SetMCPServerAgentScope(ctx context.Context, id, rawScope string) (model.MCPServer, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	normID, err := normalizeMCPServerID(id)
	if err != nil {
		return model.MCPServer{}, err
	}
	scope, err := normalizeAgentScope(rawScope)
	if err != nil || scope == "" {
		return model.MCPServer{}, invalid("agentScope must be 'all' or 'selected'")
	}
	var srv model.MCPServer
	var oldScope string
	var changed bool
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		srv, err = store.Get[model.MCPServer](ctx, tx, "SELECT data FROM mcp_servers WHERE id=?", normID)
		if err != nil {
			return err
		}
		oldScope = effectiveMCPServerAgentScope(srv)
		if oldScope == scope {
			srv.AgentScope = scope
			return nil
		}
		srv.AgentScope = scope
		srv.UpdatedAt = now()
		changed = true
		if _, err := tx.ExecContext(ctx, "UPDATE mcp_servers SET data=? WHERE id=?", store.JSON(srv), normID); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "mcp-servers"})
	})
	if err == nil && changed {
		a.evictAgentsForMCPServer(ctx, normID, oldScope, scope, srv.Enabled, srv.Enabled, nil)
	}
	return a.decorateMCPServer(srv), err
}

// SetMCPServerToolLoading switches how a managed MCP server's tool schemas are
// exposed to runtimes ('auto', 'direct', or 'on_demand').
func (a *App) SetMCPServerToolLoading(ctx context.Context, id, rawMode string) (model.MCPServer, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	normID, err := normalizeMCPServerID(id)
	if err != nil {
		return model.MCPServer{}, err
	}
	mode, err := normalizeMCPToolLoading(rawMode)
	if err != nil || mode == "" {
		return model.MCPServer{}, invalid("toolLoading must be 'auto', 'direct', or 'on_demand'")
	}
	var srv model.MCPServer
	var changed bool
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		srv, err = store.Get[model.MCPServer](ctx, tx, "SELECT data FROM mcp_servers WHERE id=?", normID)
		if err != nil {
			return err
		}
		if effectiveMCPToolLoading(srv) == mode {
			srv.ToolLoading = mode
			return nil
		}
		srv.ToolLoading = mode
		srv.UpdatedAt = now()
		changed = true
		if _, err := tx.ExecContext(ctx, "UPDATE mcp_servers SET data=? WHERE id=?", store.JSON(srv), normID); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "mcp-servers"})
	})
	if err == nil && changed {
		scope := effectiveMCPServerAgentScope(srv)
		a.evictAgentsForMCPServer(ctx, normID, scope, scope, srv.Enabled, srv.Enabled, nil)
	}
	return a.decorateMCPServer(srv), err
}

// SetMCPServerDisabledTools updates the per-tool disable list for a managed MCP
// server and evicts idle resident runtimes so the change takes effect cleanly.
func (a *App) SetMCPServerDisabledTools(ctx context.Context, id string, rawDisabled []string) (model.MCPServer, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	normID, err := normalizeMCPServerID(id)
	if err != nil {
		return model.MCPServer{}, err
	}
	disabled, err := normalizeMCPDisabledTools(rawDisabled)
	if err != nil {
		return model.MCPServer{}, err
	}
	var srv model.MCPServer
	var changed bool
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		srv, err = store.Get[model.MCPServer](ctx, tx, "SELECT data FROM mcp_servers WHERE id=?", normID)
		if err != nil {
			return err
		}
		if slices.Equal(srv.DisabledTools, disabled) {
			return nil
		}
		srv.DisabledTools = disabled
		srv.UpdatedAt = now()
		changed = true
		if _, err := tx.ExecContext(ctx, "UPDATE mcp_servers SET data=? WHERE id=?", store.JSON(srv), normID); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "mcp-servers"})
	})
	if err == nil && changed {
		scope := effectiveMCPServerAgentScope(srv)
		a.evictAgentsForMCPServer(ctx, normID, scope, scope, srv.Enabled, srv.Enabled, nil)
	}
	return a.decorateMCPServer(srv), err
}

// DeleteMCPServer removes a Lever-managed MCP server, its private secret file,
// and any Agent profile references to it.
func (a *App) DeleteMCPServer(ctx context.Context, id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	normID, err := normalizeMCPServerID(id)
	if err != nil {
		return err
	}
	var prior model.MCPServer
	var prunedAgentIDs []string
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		var getErr error
		prior, getErr = store.Get[model.MCPServer](ctx, tx, "SELECT data FROM mcp_servers WHERE id=?", normID)
		if getErr != nil {
			return getErr
		}
		res, err := tx.ExecContext(ctx, "DELETE FROM mcp_servers WHERE id=?", normID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return sql.ErrNoRows
		}
		agents, err := store.List[model.Agent](ctx, tx, "SELECT data FROM agents")
		if err != nil {
			return err
		}
		ts := now()
		for _, ag := range agents {
			if !slices.Contains(ag.Profile.MCPServers, normID) {
				continue
			}
			ag.Profile.MCPServers = slices.DeleteFunc(slices.Clone(ag.Profile.MCPServers), func(item string) bool { return item == normID })
			ag.UpdatedAt = ts
			if _, err := tx.ExecContext(ctx, "UPDATE agents SET data=? WHERE id=?", store.JSON(ag), ag.ID); err != nil {
				return err
			}
			prunedAgentIDs = append(prunedAgentIDs, ag.ID)
		}
		if err := store.Event(tx, model.Event{Type: "mcp-servers"}); err != nil {
			return err
		}
		if len(prunedAgentIDs) > 0 {
			return store.Event(tx, model.Event{Type: "agents"})
		}
		return nil
	})
	if err != nil {
		return err
	}
	_ = a.CancelMCPOAuth(normID)
	a.mcpGateway.InvalidateServer(normID)
	a.removeMCPToolCache(normID)
	a.removeMCPSecrets(normID)
	oldScope := effectiveMCPServerAgentScope(prior)
	a.evictAgentsForMCPServer(ctx, normID, oldScope, model.AgentScopeSelected, prior.Enabled, false, prunedAgentIDs)
	return nil
}

// ReconnectMCPServer resets the Host gateway connection and backoff state for
// server id, establishing a fresh upstream connection.
func (a *App) ReconnectMCPServer(ctx context.Context, id string) (model.MCPServer, error) {
	normID, err := normalizeMCPServerID(id)
	if err != nil {
		return model.MCPServer{}, err
	}
	srv, err := store.Get[model.MCPServer](ctx, a.Store.ReadDB(), "SELECT data FROM mcp_servers WHERE id=?", normID)
	if err != nil {
		return model.MCPServer{}, err
	}
	a.removeMCPToolCache(normID)
	connErr := a.mcpGateway.ReconnectServer(ctx, srv)
	_ = a.Store.Write(ctx, func(tx *sql.Tx) error {
		return store.Event(tx, model.Event{Type: "mcp-servers"})
	})
	decorated := a.decorateMCPServer(srv)
	if connErr != nil {
		return decorated, connErr
	}
	return decorated, nil
}

func (a *App) resolveMCPServerForRuntime(srv model.MCPServer, secrets mcpSecretsFile) (provider.ManagedMCPServer, []string, error) {
	resolved := provider.ManagedMCPServer{
		ID:        srv.ID,
		Name:      srv.Name,
		Transport: srv.Transport,
	}
	var secretVals []string
	missingSet := map[string]bool{}
	addSecret := func(v string) {
		if len(v) >= 4 && !slices.Contains(secretVals, v) {
			secretVals = append(secretVals, v)
		}
	}
	addResolved := func(vals []string) {
		for _, v := range vals {
			addSecret(v)
		}
	}
	addMissing := func(names []string) {
		for _, n := range names {
			missingSet[n] = true
		}
	}
	if srv.Transport == "stdio" {
		cmd, miss, vals := expandMCPEnvString(srv.Command, os.LookupEnv)
		addMissing(miss)
		addResolved(vals)
		args, miss, vals := expandMCPSlice(srv.Args, os.LookupEnv)
		addMissing(miss)
		addResolved(vals)
		resolved.Command = cmd
		resolved.Args = args
		if len(srv.Env)+len(secrets.Env) > 0 {
			env := make(map[string]string, len(srv.Env)+len(secrets.Env))
			for k, rawVal := range srv.Env {
				val, miss, vals := expandMCPEnvString(rawVal, os.LookupEnv)
				addMissing(miss)
				addResolved(vals)
				if k == playwrightExtensionTokenEnv {
					if norm := normalizePlaywrightExtensionToken(val); norm != "" {
						val = norm
					}
				}
				env[k] = val
			}
			for k, rawVal := range secrets.Env {
				addSecret(rawVal)
				val, miss, vals := expandMCPEnvString(rawVal, os.LookupEnv)
				addMissing(miss)
				addResolved(vals)
				if k == playwrightExtensionTokenEnv {
					if norm := normalizePlaywrightExtensionToken(val); norm != "" {
						val = norm
					}
				}
				env[k] = val
				addSecret(val)
			}
			resolved.Env = env
		}
	} else {
		rawURL, miss, vals := expandMCPEnvString(srv.URL, os.LookupEnv)
		addMissing(miss)
		addResolved(vals)
		resolved.URL = rawURL
		if len(srv.Headers)+len(secrets.Headers) > 0 {
			headers := make(map[string]string, len(srv.Headers)+len(secrets.Headers))
			for k, rawVal := range srv.Headers {
				val, miss, vals := expandMCPEnvString(rawVal, os.LookupEnv)
				addMissing(miss)
				addResolved(vals)
				headers[k] = val
			}
			for k, rawVal := range secrets.Headers {
				addSecret(rawVal)
				val, miss, vals := expandMCPEnvString(rawVal, os.LookupEnv)
				addMissing(miss)
				addResolved(vals)
				headers[k] = val
				addSecret(val)
			}
			resolved.Headers = headers
		}
	}
	if secrets.OAuth != nil {
		addSecret(secrets.OAuth.AccessToken)
		addSecret(secrets.OAuth.RefreshToken)
		addSecret(secrets.OAuth.ClientSecret)
	}
	if len(missingSet) > 0 {
		names := slices.Sorted(maps.Keys(missingSet))
		return resolved, secretVals, fmt.Errorf("missing required environment variable(s): %s", strings.Join(names, ", "))
	}
	return resolved, secretVals, nil
}

func resolveMCPServerWithSecrets(srv model.MCPServer, secrets mcpSecretsFile) (provider.ManagedMCPServer, []string) {
	var a *App
	resolved, secretVals, err := a.resolveMCPServerForRuntime(srv, secrets)
	if err == nil {
		return resolved, secretVals
	}
	// Fallback preserving unexpanded raw values for callers that ignore errors.
	fallback := provider.ManagedMCPServer{
		ID:        srv.ID,
		Name:      srv.Name,
		Transport: srv.Transport,
		Command:   srv.Command,
		Args:      slices.Clone(srv.Args),
		URL:       srv.URL,
	}
	if srv.Transport == "stdio" && len(srv.Env)+len(secrets.Env) > 0 {
		fallback.Env = make(map[string]string, len(srv.Env)+len(secrets.Env))
		maps.Copy(fallback.Env, srv.Env)
		maps.Copy(fallback.Env, secrets.Env)
	} else if srv.Transport != "stdio" && len(srv.Headers)+len(secrets.Headers) > 0 {
		fallback.Headers = make(map[string]string, len(srv.Headers)+len(secrets.Headers))
		maps.Copy(fallback.Headers, srv.Headers)
		maps.Copy(fallback.Headers, secrets.Headers)
	}
	return fallback, secretVals
}

func (a *App) resolveManagedMCPServer(srv model.MCPServer) (provider.ManagedMCPServer, []string, error) {
	secrets, err := a.readMCPSecrets(srv.ID)
	if err != nil {
		return provider.ManagedMCPServer{}, nil, err
	}
	return a.resolveMCPServerForRuntime(srv, secrets)
}

func (a *App) resolveAgentMCPServers(ctx context.Context, ids []string) ([]provider.ManagedMCPServer, error) {
	rows, err := a.MCPServers(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		selected[id] = true
	}
	var out []provider.ManagedMCPServer
	for _, srv := range rows {
		if !srv.Enabled {
			continue
		}
		if effectiveMCPServerAgentScope(srv) != model.AgentScopeAll && !selected[srv.ID] {
			continue
		}
		resolved, _, err := a.resolveManagedMCPServer(srv)
		if err != nil {
			return nil, fmt.Errorf("load credentials for MCP server %q: %w", srv.ID, err)
		}
		out = append(out, resolved)
	}
	return out, nil
}

func mcpServerSurfaceRevision(srv model.MCPServer) string {
	h := sha256.New()
	raw, _ := json.Marshal(struct {
		ID            string   `json:"id"`
		Transport     string   `json:"transport"`
		Command       string   `json:"command,omitempty"`
		Args          []string `json:"args,omitempty"`
		URL           string   `json:"url,omitempty"`
		ToolLoading   string   `json:"toolLoading,omitempty"`
		DisabledTools []string `json:"disabledTools,omitempty"`
	}{
		ID:            srv.ID,
		Transport:     srv.Transport,
		Command:       srv.Command,
		Args:          srv.Args,
		URL:           srv.URL,
		ToolLoading:   effectiveMCPToolLoading(srv),
		DisabledTools: srv.DisabledTools,
	})
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func scrubSecrets(text string, secretVals []string) string {
	out := text
	for _, secret := range secretVals {
		if secret != "" {
			out = strings.ReplaceAll(out, secret, "***")
		}
	}
	return clipRunes(strings.TrimSpace(out), mcpProbeErrMaxRune)
}

func mergeProcessEnv(base []string, extra map[string]string) []string {
	if len(extra) == 0 {
		return base
	}
	drop := make(map[string]bool, len(extra))
	for k := range extra {
		drop[strings.ToUpper(k)] = true
	}
	out := make([]string, 0, len(base)+len(extra))
	for _, entry := range base {
		k, _, _ := strings.Cut(entry, "=")
		if !drop[strings.ToUpper(k)] {
			out = append(out, entry)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(extra)) {
		out = append(out, k+"="+extra[k])
	}
	return out
}

func probeResolvedMCPServer(ctx context.Context, a *App, srv model.MCPServer, resolved provider.ManagedMCPServer, secretVals []string, useOAuth bool, chromeCfg chromeDevToolsPreflightConfig) model.MCPProbeResult {
	res, _, _ := probeResolvedMCPServerWithTools(ctx, a, srv, resolved, secretVals, useOAuth, chromeCfg)
	return res
}

func probeResolvedMCPServerWithTools(ctx context.Context, a *App, srv model.MCPServer, resolved provider.ManagedMCPServer, secretVals []string, useOAuth bool, chromeCfg chromeDevToolsPreflightConfig) (model.MCPProbeResult, []*mcp.Tool, string) {
	probeCtx, cancel := context.WithTimeout(ctx, mcpProbeTimeout)
	defer cancel()

	result := model.MCPProbeResult{
		ProbedAt: now(),
	}
	if errCode, errMsg := preflightChromeDevTools(probeCtx, resolved, chromeCfg); errMsg != "" {
		result.ErrorCode = errCode
		result.Error = scrubSecrets(errMsg, secretVals)
		return result, nil, ""
	}

	session, cmd, _, connErr := connectMCPUpstream(probeCtx, a, srv, resolved, useOAuth, "", nil, false)
	if connErr != nil {
		if isProbeAuthRequired(connErr, resolved, useOAuth) {
			result.AuthRequired = true
			result.ErrorCode = "oauth_required"
		}
		result.Error = scrubSecrets(connErr.Error(), secretVals)
		return result, nil, ""
	}
	defer closeMCPUpstream(session, cmd)

	var rawTools []*mcp.Tool
	var listErr error
	for tool, iterErr := range session.Tools(probeCtx, nil) {
		if iterErr != nil {
			listErr = iterErr
			break
		}
		cp := *tool
		rawTools = append(rawTools, &cp)
	}
	if listErr != nil {
		if isProbeAuthRequired(listErr, resolved, useOAuth) {
			result.AuthRequired = true
			result.ErrorCode = "oauth_required"
		}
		result.Error = scrubSecrets(listErr.Error(), secretVals)
		return result, nil, ""
	}
	sortMCPTools(rawTools)

	var instructions string
	if initRes := session.InitializeResult(); initRes != nil {
		instructions = initRes.Instructions
	}

	tools, totalTokens := summarizeMCPToolsForProbe(rawTools)
	result.OK = true
	result.ToolCount = len(rawTools)
	result.EstimatedTokens = totalTokens
	result.Tools = tools
	return result, rawTools, instructions
}

func isProbeAuthRequired(err error, resolved provider.ManagedMCPServer, useOAuth bool) bool {
	if resolved.Transport == "stdio" || err == nil {
		return false
	}
	var authErr *mcpAuthChallengeError
	if errors.As(err, &authErr) {
		if len(authErr.WWWAuthenticate) > 0 || useOAuth || !hasExplicitAuthHeader(resolved.Headers) {
			return true
		}
	}
	if !hasExplicitAuthHeader(resolved.Headers) && isMCPAuthRequiredErr(err) {
		return true
	}
	return false
}

func canReuseSavedSecretsForProbe(prior model.MCPServer, input model.MCPServerInput) bool {
	transport := strings.ToLower(strings.TrimSpace(input.Transport))
	if prior.Transport == "stdio" || transport == "stdio" {
		return prior.Transport == transport && strings.TrimSpace(input.Command) == prior.Command
	}
	return sameURLOrigin(prior.URL, input.URL)
}

// ProbeMCPServerInput tests connectivity and discovers tools for an unsaved or
// edited MCP server configuration without persisting anything to disk.
func (a *App) ProbeMCPServerInput(ctx context.Context, input model.MCPServerInput, existingID string) (model.MCPProbeResult, error) {
	probeInput := input
	if strings.TrimSpace(probeInput.ID) == "" {
		probeInput.ID = "probe-preview"
	}
	if strings.TrimSpace(probeInput.Name) == "" {
		probeInput.Name = "probe-preview"
	}

	var prior *model.MCPServer
	var priorSecrets mcpSecretsFile
	var savedID string
	if strings.TrimSpace(existingID) != "" {
		normID, err := normalizeMCPServerID(existingID)
		if err != nil {
			return model.MCPProbeResult{}, err
		}
		existing, err := store.Get[model.MCPServer](ctx, a.Store.ReadDB(), "SELECT data FROM mcp_servers WHERE id=?", normID)
		if err != nil {
			return model.MCPProbeResult{}, err
		}
		prior = &existing
		if canReuseSavedSecretsForProbe(existing, probeInput) {
			savedID = normID
			priorSecrets, err = a.readMCPSecrets(normID)
			if err != nil {
				return model.MCPProbeResult{}, err
			}
		}
	}

	srv, secrets, _, _, err := prepareMCPServer(probeInput, prior, priorSecrets)
	if err != nil {
		return model.MCPProbeResult{}, err
	}
	if savedID != "" {
		srv.ID = savedID
	} else {
		srv.ID = ""
	}
	resolved, secretVals, expandErr := a.resolveMCPServerForRuntime(srv, secrets)
	if expandErr != nil {
		return model.MCPProbeResult{
			ProbedAt: now(),
			Error:    scrubSecrets(expandErr.Error(), secretVals),
		}, nil
	}
	useOAuth := effectiveMCPAuthMode(srv, secrets) == model.MCPAuthModeOAuth
	return probeResolvedMCPServer(ctx, a, srv, resolved, secretVals, useOAuth, a.chromePreflightCfg()), nil
}

// ProbeMCPServer connects to a managed MCP server on demand, discovers its tool
// manifest and approximate token footprint, and persists the result.
func (a *App) ProbeMCPServer(ctx context.Context, id string) (model.MCPServer, error) {
	normID, err := normalizeMCPServerID(id)
	if err != nil {
		return model.MCPServer{}, err
	}
	srv, err := store.Get[model.MCPServer](ctx, a.Store.ReadDB(), "SELECT data FROM mcp_servers WHERE id=?", normID)
	if err != nil {
		return model.MCPServer{}, err
	}
	secrets, err := a.readMCPSecrets(normID)
	if err != nil {
		return model.MCPServer{}, err
	}
	var result model.MCPProbeResult
	var probedTools []*mcp.Tool
	var probedInstructions string
	resolved, secretVals, expandErr := a.resolveMCPServerForRuntime(srv, secrets)
	if expandErr != nil {
		result = model.MCPProbeResult{
			ProbedAt: now(),
			Error:    scrubSecrets(expandErr.Error(), secretVals),
		}
	} else {
		useOAuth := effectiveMCPAuthMode(srv, secrets) == model.MCPAuthModeOAuth
		result, probedTools, probedInstructions = probeResolvedMCPServerWithTools(ctx, a, srv, resolved, secretVals, useOAuth, a.chromePreflightCfg())
	}
	if result.OK {
		_ = a.writeMCPToolCache(srv, "", probedInstructions, probedTools)
	}

	var updated model.MCPServer
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		cur, err := store.Get[model.MCPServer](ctx, tx, "SELECT data FROM mcp_servers WHERE id=?", normID)
		if err != nil {
			return err
		}
		if cur.UpdatedAt != srv.UpdatedAt {
			updated = cur
			return nil
		}
		cur.Probe = &result
		updated = cur
		if _, err := tx.ExecContext(ctx, "UPDATE mcp_servers SET data=? WHERE id=?", store.JSON(cur), normID); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "mcp-servers"})
	})
	return a.decorateMCPServer(updated), err
}
