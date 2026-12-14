package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"lever/internal/device"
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
	Env     map[string]string `json:"env,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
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
	if len(secrets.Env) == 0 && len(secrets.Headers) == 0 {
		a.removeMCPSecrets(id)
		return nil
	}
	dir := a.mcpSecretsDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := json.Marshal(secrets)
	if err != nil {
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
	if err := os.Rename(tmpPath, a.mcpSecretPath(id)); err != nil {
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
	if id == "lever" {
		return "", invalid(`"lever" is reserved for Lever's built-in MCP server`)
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

func prepareMCPServer(input model.MCPServerInput, prior *model.MCPServer, priorSecrets mcpSecretsFile) (model.MCPServer, mcpSecretsFile, bool, error) {
	id, err := normalizeMCPServerID(input.ID)
	if err != nil {
		return model.MCPServer{}, mcpSecretsFile{}, false, err
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsAny(name, "\x00\r\n") {
		return model.MCPServer{}, mcpSecretsFile{}, false, invalid("MCP server name is required (up to 100 characters)")
	}
	description := strings.TrimSpace(input.Description)
	if utf8.RuneCountInString(description) > 240 || strings.ContainsAny(description, "\x00\r\n") {
		return model.MCPServer{}, mcpSecretsFile{}, false, invalid("MCP server description must be at most 240 characters on one line")
	}
	transport := strings.ToLower(strings.TrimSpace(input.Transport))
	if transport != "stdio" && transport != "http" {
		return model.MCPServer{}, mcpSecretsFile{}, false, invalid("Transport must be stdio or http")
	}
	scope, err := normalizeAgentScope(input.AgentScope)
	if err != nil {
		return model.MCPServer{}, mcpSecretsFile{}, false, err
	}
	if scope == "" {
		if prior != nil {
			scope = effectiveMCPServerAgentScope(*prior)
		} else {
			scope = model.AgentScopeSelected
		}
	}

	clearSet := make(map[string]bool, len(input.ClearSecrets))
	for _, k := range input.ClearSecrets {
		if trimmed := strings.TrimSpace(k); trimmed != "" {
			clearSet[trimmed] = true
		}
	}

	ts := now()
	srv := model.MCPServer{
		ID:          id,
		Name:        name,
		Description: description,
		Transport:   transport,
		Enabled:     input.Enabled,
		AgentScope:  scope,
		CreatedAt:   ts,
		UpdatedAt:   ts,
	}
	var secrets mcpSecretsFile
	if transport == "stdio" {
		cmd := strings.TrimSpace(input.Command)
		if cmd == "" || len(cmd) > 4096 || strings.ContainsAny(cmd, "\x00\r\n") {
			return srv, secrets, false, invalid("Executable command is required for stdio MCP servers")
		}
		if len(input.Args) > maxMCPServerArgs {
			return srv, secrets, false, invalid(fmt.Sprintf("At most %d arguments are allowed", maxMCPServerArgs))
		}
		args := make([]string, 0, len(input.Args))
		for _, arg := range input.Args {
			if len(arg) > 4096 || strings.ContainsRune(arg, '\x00') {
				return srv, secrets, false, invalid("Invalid MCP server argument")
			}
			args = append(args, arg)
		}
		plain, err := normalizeMCPMap(input.Env, false)
		if err != nil {
			return srv, secrets, false, err
		}
		secEnv, secKeys, err := mergeMCPSecretMap(priorSecrets.Env, input.SecretEnv, plain, clearSet, false)
		if err != nil {
			return srv, secrets, false, err
		}
		if len(plain) == 0 {
			plain = nil
		}
		srv.Command = cmd
		srv.Args = args
		srv.Env = plain
		srv.SecretEnvKeys = secKeys
		secrets.Env = secEnv
	} else {
		rawURL := strings.TrimSpace(input.URL)
		if rawURL == "" || len(rawURL) > 4096 || strings.ContainsAny(rawURL, "\x00\r\n") {
			return srv, secrets, false, invalid("Endpoint URL is required for HTTP MCP servers")
		}
		parsed, err := url.Parse(rawURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
			return srv, secrets, false, invalid("Endpoint URL must be an http:// or https:// address without embedded credentials")
		}
		plain, err := normalizeMCPMap(input.Headers, true)
		if err != nil {
			return srv, secrets, false, err
		}
		secHeaders, secKeys, err := mergeMCPSecretMap(priorSecrets.Headers, input.SecretHeaders, plain, clearSet, true)
		if err != nil {
			return srv, secrets, false, err
		}
		if len(plain) == 0 {
			plain = nil
		}
		srv.URL = rawURL
		srv.Headers = plain
		srv.SecretHeaderKeys = secKeys
		secrets.Headers = secHeaders
	}

	connectionChanged := true
	if prior != nil {
		srv.CreatedAt = prior.CreatedAt
		connectionChanged = prior.Transport != srv.Transport ||
			prior.Command != srv.Command ||
			!slices.Equal(prior.Args, srv.Args) ||
			!maps.Equal(prior.Env, srv.Env) ||
			!maps.Equal(priorSecrets.Env, secrets.Env) ||
			prior.URL != srv.URL ||
			!maps.Equal(prior.Headers, srv.Headers) ||
			!maps.Equal(priorSecrets.Headers, secrets.Headers)
		if !connectionChanged {
			srv.Probe = prior.Probe
		}
	}
	return srv, secrets, connectionChanged, nil
}

func effectiveMCPServerAgentScope(srv model.MCPServer) string {
	if srv.AgentScope == model.AgentScopeAll {
		return model.AgentScopeAll
	}
	return model.AgentScopeSelected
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
		items[i].AgentScope = effectiveMCPServerAgentScope(items[i])
	}
	return items, nil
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

	srv, secrets, connectionChanged, err := prepareMCPServer(input, prior, priorSecrets)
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
	if creating || connectionChanged || (prior != nil && (prior.Enabled != srv.Enabled || effectiveMCPServerAgentScope(*prior) != effectiveMCPServerAgentScope(srv))) {
		a.evictRuntimeSessionsAsync(provider.EvictFilter{All: true})
	}
	needsCuaRestart := false
	if srv.ID == cuaDriverMCPID {
		prevGrant := prior != nil && cuaHasExistingProfileGrant(prior.Args)
		nextGrant := cuaHasExistingProfileGrant(srv.Args)
		needsCuaRestart = prevGrant != nextGrant
	}
	return srv, needsCuaRestart, nil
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
		return store.Event(tx, model.Event{Type: "mcp-servers"})
	})
	if err == nil && changed {
		a.evictRuntimeSessionsAsync(provider.EvictFilter{All: true})
	}
	srv.AgentScope = effectiveMCPServerAgentScope(srv)
	return srv, err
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
	var changed bool
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		srv, err = store.Get[model.MCPServer](ctx, tx, "SELECT data FROM mcp_servers WHERE id=?", normID)
		if err != nil {
			return err
		}
		if effectiveMCPServerAgentScope(srv) == scope {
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
		a.evictRuntimeSessionsAsync(provider.EvictFilter{All: true})
	}
	return srv, err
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
	var prunedAgents bool
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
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
			prunedAgents = true
		}
		if err := store.Event(tx, model.Event{Type: "mcp-servers"}); err != nil {
			return err
		}
		if prunedAgents {
			return store.Event(tx, model.Event{Type: "agents"})
		}
		return nil
	})
	if err != nil {
		return err
	}
	a.removeMCPSecrets(normID)
	a.evictRuntimeSessionsAsync(provider.EvictFilter{All: true})
	return nil
}

func resolveMCPServerWithSecrets(srv model.MCPServer, secrets mcpSecretsFile) (provider.ManagedMCPServer, []string) {
	resolved := provider.ManagedMCPServer{
		ID:        srv.ID,
		Name:      srv.Name,
		Transport: srv.Transport,
		Command:   srv.Command,
		Args:      slices.Clone(srv.Args),
		URL:       srv.URL,
	}
	var secretVals []string
	if srv.Transport == "stdio" {
		if len(srv.Env)+len(secrets.Env) > 0 {
			env := make(map[string]string, len(srv.Env)+len(secrets.Env))
			for k, v := range srv.Env {
				if k == playwrightExtensionTokenEnv {
					if norm := normalizePlaywrightExtensionToken(v); norm != "" {
						v = norm
					}
				}
				env[k] = v
			}
			for k, v := range secrets.Env {
				rawVal := v
				if k == playwrightExtensionTokenEnv {
					if norm := normalizePlaywrightExtensionToken(v); norm != "" {
						v = norm
					}
				}
				env[k] = v
				if len(v) >= 4 {
					secretVals = append(secretVals, v)
				}
				if rawVal != v && len(rawVal) >= 4 {
					secretVals = append(secretVals, rawVal)
				}
			}
			resolved.Env = env
		}
	} else {
		if len(srv.Headers)+len(secrets.Headers) > 0 {
			headers := make(map[string]string, len(srv.Headers)+len(secrets.Headers))
			maps.Copy(headers, srv.Headers)
			for k, v := range secrets.Headers {
				headers[k] = v
				if len(v) >= 4 {
					secretVals = append(secretVals, v)
				}
			}
			resolved.Headers = headers
		}
	}
	return resolved, secretVals
}

func (a *App) resolveManagedMCPServer(srv model.MCPServer) (provider.ManagedMCPServer, []string, error) {
	secrets, err := a.readMCPSecrets(srv.ID)
	if err != nil {
		return provider.ManagedMCPServer{}, nil, err
	}
	resolved, secretVals := resolveMCPServerWithSecrets(srv, secrets)
	return resolved, secretVals, nil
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

type probeHeaderRoundTripper struct {
	base    http.RoundTripper
	headers map[string]string
}

func (t *probeHeaderRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	for k, v := range t.headers {
		out.Header.Set(k, v)
	}
	return t.base.RoundTrip(out)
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

func probeResolvedMCPServer(ctx context.Context, resolved provider.ManagedMCPServer, secretVals []string, chromeCfg chromeDevToolsPreflightConfig) model.MCPProbeResult {
	probeCtx, cancel := context.WithTimeout(ctx, mcpProbeTimeout)
	defer cancel()

	result := model.MCPProbeResult{
		ProbedAt: now(),
	}
	if errCode, errMsg := preflightChromeDevTools(probeCtx, resolved, chromeCfg); errMsg != "" {
		result.ErrorCode = errCode
		result.Error = scrubSecrets(errMsg, secretVals)
		return result
	}
	var transport mcp.Transport
	if resolved.Transport == "stdio" {
		commandPath := resolved.Command
		if p, err := device.Executable(resolved.Command); err == nil {
			commandPath = p
		}
		cmd := device.Command(commandPath, resolved.Args...)
		cmd.Env = mergeProcessEnv(device.Environment(), resolved.Env)
		transport = &mcp.CommandTransport{Command: cmd}
	} else {
		httpClient := &http.Client{
			Transport: &probeHeaderRoundTripper{
				base:    &http.Transport{DisableKeepAlives: true},
				headers: resolved.Headers,
			},
		}
		transport = &mcp.StreamableClientTransport{
			Endpoint:             resolved.URL,
			HTTPClient:           httpClient,
			DisableStandaloneSSE: true,
			MaxRetries:           -1,
		}
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "lever-probe", Version: "0.5.0"}, nil)
	session, connErr := client.Connect(probeCtx, transport, nil)
	if connErr != nil {
		result.Error = scrubSecrets(connErr.Error(), secretVals)
		return result
	}
	defer session.Close()

	var tools []model.MCPToolSummary
	var totalTokens, totalCount int
	var listErr error
	for tool, iterErr := range session.Tools(probeCtx, nil) {
		if iterErr != nil {
			listErr = iterErr
			break
		}
		totalCount++
		raw, _ := json.Marshal(tool)
		est := max(1, (len(raw)+3)/4)
		totalTokens += est
		if len(tools) < maxMCPProbeToolsStored {
			tools = append(tools, model.MCPToolSummary{
				Name:        tool.Name,
				Description: clipRunes(strings.TrimSpace(tool.Description), mcpProbeToolDescMaxRune),
				Tokens:      est,
			})
		}
	}
	if listErr != nil {
		result.Error = scrubSecrets(listErr.Error(), secretVals)
		return result
	}
	result.OK = true
	result.ToolCount = totalCount
	result.EstimatedTokens = totalTokens
	result.Tools = tools
	return result
}

func canReuseSavedSecretsForProbe(prior model.MCPServer, input model.MCPServerInput) bool {
	transport := strings.ToLower(strings.TrimSpace(input.Transport))
	if prior.Transport != transport {
		return false
	}
	if transport == "stdio" {
		return strings.TrimSpace(input.Command) == prior.Command
	}
	priorURL, err1 := url.Parse(strings.TrimSpace(prior.URL))
	nextURL, err2 := url.Parse(strings.TrimSpace(input.URL))
	if err1 != nil || err2 != nil {
		return false
	}
	return strings.EqualFold(priorURL.Scheme, nextURL.Scheme) && strings.EqualFold(priorURL.Host, nextURL.Host)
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
			priorSecrets, err = a.readMCPSecrets(normID)
			if err != nil {
				return model.MCPProbeResult{}, err
			}
		}
	}

	srv, secrets, _, err := prepareMCPServer(probeInput, prior, priorSecrets)
	if err != nil {
		return model.MCPProbeResult{}, err
	}
	resolved, secretVals := resolveMCPServerWithSecrets(srv, secrets)
	return probeResolvedMCPServer(ctx, resolved, secretVals, a.chromePreflightCfg()), nil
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
	resolved, secretVals, err := a.resolveManagedMCPServer(srv)
	if err != nil {
		return model.MCPServer{}, err
	}

	result := probeResolvedMCPServer(ctx, resolved, secretVals, a.chromePreflightCfg())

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
	updated.AgentScope = effectiveMCPServerAgentScope(updated)
	return updated, err
}
