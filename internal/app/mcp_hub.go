package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
	"lever/internal/workspace"
)

const (
	mcpAutoTokenThreshold = 4000
	mcpAutoToolThreshold  = 20
	mcpHubMetaTokens      = 650
	mcpHubMetaTools       = 3
	mcpHubSearchDefaultK  = 6
	mcpHubSearchMaxK      = 12
	mcpHubLazyLoadTimeout = 8 * time.Second
)

type mcpHubServerPlan struct {
	Direct   []model.MCPServer
	Deferred []model.MCPServer
}

type mcpFootprintEntry struct {
	srv    model.MCPServer
	tools  int
	tokens int
	known  bool
}

// planAgentMCPServers partitions an Agent's enabled MCP servers into direct
// (/mcp/s/{id}) and on-demand (/mcp/hub) sets. Small setups and Claude Code on
// official Anthropic API stay direct; oversized auto sets greedily fold the
// heaviest servers into /mcp/hub while keeping small servers direct.
func (a *App) planAgentMCPServers(rows []model.MCPServer, selectedIDs []string, providerConfig model.Provider, cwd string) mcpHubServerPlan {
	selected := make(map[string]bool, len(selectedIDs))
	for _, id := range selectedIDs {
		selected[id] = true
	}

	var forcedDirect []mcpFootprintEntry
	var forcedOnDemand []model.MCPServer
	var autoEntries []mcpFootprintEntry

	for _, srv := range rows {
		if !srv.Enabled {
			continue
		}
		if effectiveMCPServerAgentScope(srv) != model.AgentScopeAll && !selected[srv.ID] {
			continue
		}
		toolsCount, tokens, known := a.effectiveMCPServerFootprint(srv, cwd)
		switch effectiveMCPToolLoading(srv) {
		case model.MCPToolLoadingDirect:
			forcedDirect = append(forcedDirect, mcpFootprintEntry{srv: srv, tools: toolsCount, tokens: tokens, known: known})
		case model.MCPToolLoadingOnDemand:
			forcedOnDemand = append(forcedOnDemand, srv)
		default:
			autoEntries = append(autoEntries, mcpFootprintEntry{srv: srv, tools: toolsCount, tokens: tokens, known: known})
		}
	}

	direct := make([]model.MCPServer, 0, len(forcedDirect)+len(autoEntries))
	deferred := make([]model.MCPServer, 0, len(forcedOnDemand)+len(autoEntries))
	for _, entry := range forcedDirect {
		direct = append(direct, entry.srv)
	}
	deferred = append(deferred, forcedOnDemand...)

	if provider.ClaudeUsesNativeToolSearch(providerConfig) {
		for _, entry := range autoEntries {
			direct = append(direct, entry.srv)
		}
	} else {
		directTokens := 0
		directTools := 0
		for _, entry := range forcedDirect {
			directTokens += entry.tokens
			directTools += entry.tools
		}
		for _, entry := range autoEntries {
			directTokens += entry.tokens
			directTools += entry.tools
		}

		hubActive := len(deferred) > 0
		overBudget := func(tokens, tools int, hasHub bool) bool {
			effTokens := tokens
			effTools := tools
			if hasHub {
				effTokens += mcpHubMetaTokens
				effTools += mcpHubMetaTools
			}
			return effTokens > mcpAutoTokenThreshold || effTools > mcpAutoToolThreshold
		}

		if !overBudget(directTokens, directTools, hubActive) {
			for _, entry := range autoEntries {
				direct = append(direct, entry.srv)
			}
		} else {
			// Fold the heaviest auto servers first so small high-frequency
			// servers can remain direct when they fit within budget.
			slices.SortFunc(autoEntries, func(left, right mcpFootprintEntry) int {
				if c := cmp.Compare(right.tokens, left.tokens); c != 0 {
					return c
				}
				if c := cmp.Compare(right.tools, left.tools); c != 0 {
					return c
				}
				return strings.Compare(left.srv.ID, right.srv.ID)
			})
			for _, entry := range autoEntries {
				stillOver := overBudget(directTokens, directTools, hubActive)
				worthFolding := hubActive || entry.tokens > mcpHubMetaTokens || entry.tools > mcpHubMetaTools+1
				if stillOver && worthFolding && (entry.tokens > 0 || entry.tools > 0) {
					deferred = append(deferred, entry.srv)
					directTokens -= entry.tokens
					directTools -= entry.tools
					hubActive = true
				} else {
					direct = append(direct, entry.srv)
				}
			}
		}
	}

	slices.SortFunc(direct, func(left, right model.MCPServer) int {
		return strings.Compare(left.ID, right.ID)
	})
	slices.SortFunc(deferred, func(left, right model.MCPServer) int {
		return strings.Compare(left.ID, right.ID)
	})
	return mcpHubServerPlan{Direct: direct, Deferred: deferred}
}

func mcpHubSurfaceRevision(deferred []model.MCPServer) string {
	h := sha256.New()
	parts := make([]string, 0, len(deferred))
	for _, srv := range deferred {
		parts = append(parts, srv.ID+":"+mcpServerSurfaceRevision(srv))
	}
	slices.Sort(parts)
	raw, _ := json.Marshal(parts)
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// resolveAgentGatewayMCPServers builds secret-free loopback MCP gateway
// endpoints (/mcp/s/{id}) for every enabled MCP server assigned to the Agent.
func (a *App) resolveAgentGatewayMCPServers(ctx context.Context, ids []string, baseURL, sessionToken string) ([]provider.ManagedMCPServer, error) {
	servers, _, err := a.resolveAgentGatewayMCPServersForRun(ctx, ids, model.Provider{}, "", baseURL, sessionToken)
	return servers, err
}

// resolveAgentGatewayMCPServersForRun partitions assigned MCP servers into
// direct (/mcp/s/{id}) endpoints and an optional stateless progressive-disclosure
// hub (/mcp/hub), returning both the ManagedMCPServer list and the deferred IDs.
func (a *App) resolveAgentGatewayMCPServersForRun(ctx context.Context, ids []string, providerConfig model.Provider, cwd, baseURL, sessionToken string) ([]provider.ManagedMCPServer, []string, error) {
	rows, err := a.MCPServers(ctx)
	if err != nil {
		return nil, nil, err
	}
	servers, deferred := a.gatewayMCPServers(rows, ids, providerConfig, cwd, baseURL, sessionToken)
	return servers, deferred, nil
}

func (a *App) gatewayMCPServers(rows []model.MCPServer, ids []string, providerConfig model.Provider, cwd, baseURL, sessionToken string) ([]provider.ManagedMCPServer, []string) {
	if len(rows) == 0 || strings.TrimSpace(baseURL) == "" {
		return nil, nil
	}
	trimmedBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	makeHeaders := func() map[string]string {
		if sessionToken == "" {
			return nil
		}
		return map[string]string{"Authorization": "Bearer " + sessionToken}
	}

	plan := a.planAgentMCPServers(rows, ids, providerConfig, cwd)
	out := make([]provider.ManagedMCPServer, 0, len(plan.Direct)+1)
	for _, srv := range plan.Direct {
		out = append(out, provider.ManagedMCPServer{
			ID:        srv.ID,
			Name:      srv.Name,
			Transport: "http",
			URL:       trimmedBase + "/mcp/s/" + srv.ID,
			Headers:   makeHeaders(),
			Gateway:   true,
			Revision:  mcpServerSurfaceRevision(srv),
		})
	}
	var deferredIDs []string
	if len(plan.Deferred) > 0 {
		deferredIDs = make([]string, 0, len(plan.Deferred))
		for _, srv := range plan.Deferred {
			deferredIDs = append(deferredIDs, srv.ID)
		}
		out = append(out, provider.ManagedMCPServer{
			ID:        model.MCPHubServerID,
			Name:      "Lever MCP Tools",
			Transport: "http",
			URL:       trimmedBase + "/mcp/hub",
			Headers:   makeHeaders(),
			Gateway:   true,
			Revision:  mcpHubSurfaceRevision(plan.Deferred),
		})
	}
	return out, deferredIDs
}

type mcpHubSearchInput struct {
	Query  string `json:"query,omitempty" jsonschema:"Keywords describing the capability or tool name to search for; omit with server to browse that server's tools"`
	Server string `json:"server,omitempty" jsonschema:"Optional deferred MCP server ID to narrow the search"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Maximum matching tools to return (default 6, max 12)"`
}

type mcpHubToolMatch struct {
	Server      string `json:"server"`
	Tool        string `json:"tool"`
	ReadOnly    bool   `json:"readOnly"`
	Description string `json:"description,omitempty"`
	InputSchema any    `json:"inputSchema"`
}

type mcpHubSearchOutput struct {
	Matches          []mcpHubToolMatch `json:"matches"`
	TotalMatches     int               `json:"totalMatches"`
	AvailableServers []string          `json:"availableServers,omitempty"`
	ServerErrors     map[string]string `json:"serverErrors,omitempty"`
}

type mcpHubCallInput struct {
	Server    string         `json:"server" jsonschema:"Deferred MCP server ID returned by search_tools"`
	Tool      string         `json:"tool" jsonschema:"Exact tool name returned by search_tools"`
	Arguments map[string]any `json:"arguments,omitempty" jsonschema:"JSON object matching the tool's inputSchema"`
}

func (g *mcpGateway) buildHubInstructions(servers []model.MCPServer, cwd string, readOnly bool) string {
	var b strings.Builder
	b.WriteString("On-demand MCP servers available in this session (call search_tools to inspect exact input schemas before invoking):\n")
	for _, srv := range servers {
		toolsCount, _, known := g.app.effectiveMCPServerFootprint(srv, cwd)
		b.WriteString("- ")
		b.WriteString(srv.ID)
		if known && toolsCount > 0 {
			fmt.Fprintf(&b, " (%d tools)", toolsCount)
		}
		summary := strings.TrimSpace(srv.Description)
		if summary == "" && srv.Name != "" && !strings.EqualFold(srv.Name, srv.ID) {
			summary = strings.TrimSpace(srv.Name)
		}
		if summary != "" {
			b.WriteString(": ")
			b.WriteString(clipRunes(summary, 120))
		}
		b.WriteByte('\n')
	}
	if readOnly {
		b.WriteString("Read-only mode is active: only tools marked readOnly=true can be invoked via call_readonly_tool.")
	} else {
		b.WriteString("Use call_readonly_tool for tools marked readOnly=true and call_tool for mutating tools.")
	}
	return b.String()
}

func (g *mcpGateway) serveHubHTTP(w http.ResponseWriter, r *http.Request, owner *execution) {
	owner.mu.Lock()
	disabledWrites := owner.run.DisableWriteTools
	readOnly := g.app.isReadOnlyExecutionLocked(r.Context(), owner)
	deferredIDs := slices.Clone(owner.deferredMCPServers)
	assignedProfileIDs := slices.Clone(owner.profile.MCPServers)
	cwd := workspace.CWD(owner.session.Scope)
	owner.mu.Unlock()

	if disabledWrites || len(deferredIDs) == 0 {
		http.Error(w, "On-demand MCP hub is not enabled for this execution", http.StatusForbidden)
		return
	}

	allRows, err := store.List[model.MCPServer](r.Context(), g.app.Store.ReadDB(), "SELECT data FROM mcp_servers ORDER BY rowid")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	deferredSet := make(map[string]bool, len(deferredIDs))
	for _, id := range deferredIDs {
		deferredSet[id] = true
	}
	selectedSet := make(map[string]bool, len(assignedProfileIDs))
	for _, id := range assignedProfileIDs {
		selectedSet[id] = true
	}

	servers := make([]model.MCPServer, 0, len(deferredIDs))
	byID := make(map[string]model.MCPServer, len(deferredIDs))
	for _, srv := range allRows {
		if !srv.Enabled || !deferredSet[srv.ID] {
			continue
		}
		if effectiveMCPServerAgentScope(srv) != model.AgentScopeAll && !selectedSet[srv.ID] {
			continue
		}
		servers = append(servers, srv)
		byID[srv.ID] = srv
	}
	if len(servers) == 0 {
		http.Error(w, "No deferred MCP servers are enabled for this Agent", http.StatusForbidden)
		return
	}
	slices.SortFunc(servers, func(left, right model.MCPServer) int {
		return strings.Compare(left.ID, right.ID)
	})

	instructions := g.buildHubInstructions(servers, cwd, readOnly)
	hubSrv := mcp.NewServer(&mcp.Implementation{Name: model.MCPHubServerID, Version: "0.7.0"}, &mcp.ServerOptions{
		Instructions: instructions,
	})

	mcp.AddTool(hubSrv, &mcp.Tool{
		Name:        "search_tools",
		Description: "Search deferred MCP servers and return matching tools with their full JSON inputSchema so you can invoke them directly.",
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:   true,
			IdempotentHint: true,
		},
	}, func(callCtx context.Context, _ *mcp.CallToolRequest, in mcpHubSearchInput) (*mcp.CallToolResult, any, error) {
		out, searchErr := g.searchHubTools(callCtx, servers, byID, cwd, readOnly, in)
		if searchErr != nil {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{&mcp.TextContent{Text: searchErr.Error()}},
			}, nil, nil
		}
		encoded, _ := json.Marshal(out)
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: string(encoded)}},
		}, nil, nil
	})

	mcp.AddTool(hubSrv, &mcp.Tool{
		Name:        "call_readonly_tool",
		Description: "Invoke a read-only tool (readOnly=true) on a deferred MCP server after finding its exact name and inputSchema with search_tools.",
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint: true,
		},
	}, func(callCtx context.Context, _ *mcp.CallToolRequest, in mcpHubCallInput) (*mcp.CallToolResult, any, error) {
		res, callErr := g.invokeHubTool(callCtx, byID, cwd, owner, readOnly, true, in)
		if callErr != nil {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{&mcp.TextContent{Text: callErr.Error()}},
			}, nil, nil
		}
		return res, nil, nil
	})

	if !readOnly {
		mcp.AddTool(hubSrv, &mcp.Tool{
			Name:        "call_tool",
			Description: "Invoke a tool on a deferred MCP server after finding its exact name and inputSchema with search_tools.",
			Annotations: &mcp.ToolAnnotations{
				ReadOnlyHint: false,
			},
		}, func(callCtx context.Context, _ *mcp.CallToolRequest, in mcpHubCallInput) (*mcp.CallToolResult, any, error) {
			res, callErr := g.invokeHubTool(callCtx, byID, cwd, owner, false, false, in)
			if callErr != nil {
				return &mcp.CallToolResult{
					IsError: true,
					Content: []mcp.Content{&mcp.TextContent{Text: callErr.Error()}},
				}, nil, nil
			}
			return res, nil, nil
		})
	}

	mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return hubSrv }, &mcp.StreamableHTTPOptions{Stateless: true}).ServeHTTP(w, r)
}

func (g *mcpGateway) searchHubTools(
	ctx context.Context,
	servers []model.MCPServer,
	byID map[string]model.MCPServer,
	cwd string,
	readOnly bool,
	in mcpHubSearchInput,
) (mcpHubSearchOutput, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = mcpHubSearchDefaultK
	}
	if limit > mcpHubSearchMaxK {
		limit = mcpHubSearchMaxK
	}

	var targets []model.MCPServer
	filterSrv := strings.ToLower(strings.TrimSpace(in.Server))
	if filterSrv != "" {
		srv, ok := byID[filterSrv]
		if !ok {
			ids := make([]string, 0, len(servers))
			for _, s := range servers {
				ids = append(ids, s.ID)
			}
			return mcpHubSearchOutput{}, fmt.Errorf("deferred MCP server %q is not available in this session (available: %s)", filterSrv, strings.Join(ids, ", "))
		}
		targets = []model.MCPServer{srv}
	} else {
		targets = servers
	}

	type loadedServer struct {
		srv   model.MCPServer
		tools []*mcp.Tool
		err   error
	}
	loaded := make([]loadedServer, len(targets))
	var wg sync.WaitGroup
	for i, srv := range targets {
		wg.Add(1)
		go func(idx int, server model.MCPServer) {
			defer wg.Done()
			loadCtx, cancel := context.WithTimeout(ctx, mcpHubLazyLoadTimeout)
			defer cancel()
			tools, _, err := g.loadServerTools(loadCtx, server, cwd, false)
			loaded[idx] = loadedServer{srv: server, tools: tools, err: err}
		}(i, srv)
	}
	wg.Wait()

	serverErrors := map[string]string{}
	queryTerms := tokenizeMCPQuery(in.Query)
	rawQueryLower := strings.ToLower(strings.TrimSpace(in.Query))

	type scoredCandidate struct {
		match mcpHubToolMatch
		score float64
	}
	var candidates []scoredCandidate

	for _, item := range loaded {
		if item.err != nil {
			serverErrors[item.srv.ID] = item.err.Error()
			continue
		}
		disabledSet := make(map[string]bool, len(item.srv.DisabledTools))
		for _, name := range item.srv.DisabledTools {
			disabledSet[name] = true
		}
		for _, tool := range item.tools {
			if !mcpToolAllowed(tool, disabledSet, readOnly) {
				continue
			}
			score := 1.0
			if len(queryTerms) > 0 {
				score = scoreMCPToolMatch(item.srv, tool, rawQueryLower, queryTerms)
				if score <= 0 {
					continue
				}
			}
			schema := tool.InputSchema
			if schema == nil {
				schema = json.RawMessage(`{"type":"object"}`)
			}
			candidates = append(candidates, scoredCandidate{
				match: mcpHubToolMatch{
					Server:      item.srv.ID,
					Tool:        tool.Name,
					ReadOnly:    tool.Annotations != nil && tool.Annotations.ReadOnlyHint,
					Description: strings.TrimSpace(tool.Description),
					InputSchema: schema,
				},
				score: score,
			})
		}
	}

	slices.SortFunc(candidates, func(left, right scoredCandidate) int {
		if c := cmp.Compare(right.score, left.score); c != 0 {
			return c
		}
		if c := strings.Compare(left.match.Server, right.match.Server); c != 0 {
			return c
		}
		return strings.Compare(left.match.Tool, right.match.Tool)
	})

	total := len(candidates)
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	matches := make([]mcpHubToolMatch, 0, len(candidates))
	for _, c := range candidates {
		matches = append(matches, c.match)
	}

	out := mcpHubSearchOutput{
		Matches:      matches,
		TotalMatches: total,
	}
	if len(matches) == 0 {
		out.AvailableServers = make([]string, 0, len(servers))
		for _, s := range servers {
			out.AvailableServers = append(out.AvailableServers, s.ID)
		}
	}
	if len(serverErrors) > 0 {
		out.ServerErrors = serverErrors
	}
	return out, nil
}

func (g *mcpGateway) invokeHubTool(
	ctx context.Context,
	byID map[string]model.MCPServer,
	cwd string,
	owner *execution,
	sessionReadOnly bool,
	requireReadOnly bool,
	in mcpHubCallInput,
) (*mcp.CallToolResult, error) {
	serverID := strings.ToLower(strings.TrimSpace(in.Server))
	toolName := strings.TrimSpace(in.Tool)
	if serverID == "" || toolName == "" {
		return nil, errors.New("both server and tool are required")
	}
	srv, ok := byID[serverID]
	if !ok {
		return nil, fmt.Errorf("MCP server %q is not enabled in this session's deferred hub", serverID)
	}
	if slices.Contains(srv.DisabledTools, toolName) {
		return nil, fmt.Errorf("MCP tool %q is disabled on server %q", toolName, serverID)
	}

	// Ensure upstream is connected and verify live tool metadata (including
	// ReadOnlyHint) before invoking, so stale cache cannot bypass read-only mode.
	entry, err := g.ensureConnected(ctx, srv, cwd)
	if err != nil {
		return nil, err
	}
	entry.mu.Lock()
	liveTools := slices.Clone(entry.tools)
	entry.mu.Unlock()

	var matched *mcp.Tool
	for _, t := range liveTools {
		if t != nil && t.Name == toolName {
			matched = t
			break
		}
	}
	if matched == nil {
		suggestions := make([]string, 0, min(8, len(liveTools)))
		for _, t := range liveTools {
			if t != nil && t.Name != "" && !slices.Contains(srv.DisabledTools, t.Name) && len(suggestions) < 8 {
				suggestions = append(suggestions, t.Name)
			}
		}
		return nil, fmt.Errorf("tool %q was not found on MCP server %q (call search_tools with server=%q; available tools include: %s)", toolName, serverID, serverID, strings.Join(suggestions, ", "))
	}

	toolReadOnly := matched.Annotations != nil && matched.Annotations.ReadOnlyHint
	if (sessionReadOnly || requireReadOnly) && !toolReadOnly {
		if sessionReadOnly {
			return nil, fmt.Errorf("tool %q on %q is not marked read-only and cannot run in read-only mode", toolName, serverID)
		}
		return nil, fmt.Errorf("tool %q on %q is not marked read-only; invoke it with call_tool instead", toolName, serverID)
	}

	var rawArgs json.RawMessage
	if in.Arguments != nil {
		encoded, err := json.Marshal(in.Arguments)
		if err != nil {
			return nil, fmt.Errorf("invalid arguments: %w", err)
		}
		rawArgs = encoded
	}
	return g.callTool(ctx, srv, cwd, owner, toolName, rawArgs, sessionReadOnly || requireReadOnly)
}

func tokenizeMCPQuery(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(tok string) {
		tok = strings.ToLower(strings.TrimSpace(tok))
		if tok == "" || seen[tok] {
			return
		}
		seen[tok] = true
		out = append(out, tok)
	}

	var cur strings.Builder
	flushWord := func() {
		if cur.Len() == 0 {
			return
		}
		word := cur.String()
		cur.Reset()
		add(word)
		// Split camelCase segments so "createIssue" yields "create" and "issue".
		var seg strings.Builder
		var prev rune
		for i, r := range word {
			if i > 0 && unicode.IsUpper(r) && (unicode.IsLower(prev) || unicode.IsDigit(prev)) {
				add(seg.String())
				seg.Reset()
			}
			seg.WriteRune(r)
			prev = r
		}
		if seg.Len() > 0 && seg.Len() < len(word) {
			add(seg.String())
		}
	}

	var cjkRunes []rune
	flushCJK := func() {
		if len(cjkRunes) == 0 {
			return
		}
		if len(cjkRunes) == 1 {
			add(string(cjkRunes))
		} else {
			add(string(cjkRunes))
			for i := 0; i+1 < len(cjkRunes); i++ {
				add(string(cjkRunes[i : i+2]))
			}
		}
		cjkRunes = cjkRunes[:0]
	}

	for _, r := range trimmed {
		switch {
		case unicode.Is(unicode.Han, r):
			flushWord()
			cjkRunes = append(cjkRunes, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushCJK()
			cur.WriteRune(r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return out
}

func extractSchemaPropertyKeys(schema any) []string {
	if schema == nil {
		return nil
	}
	raw, err := json.Marshal(schema)
	if err != nil {
		return nil
	}
	var parsed struct {
		Properties map[string]any `json:"properties"`
	}
	if json.Unmarshal(raw, &parsed) != nil || len(parsed.Properties) == 0 {
		return nil
	}
	keys := make([]string, 0, len(parsed.Properties))
	for k := range parsed.Properties {
		keys = append(keys, strings.ToLower(k))
	}
	return keys
}

func scoreMCPToolMatch(srv model.MCPServer, tool *mcp.Tool, rawQueryLower string, queryTerms []string) float64 {
	nameLower := strings.ToLower(tool.Name)
	srvIDLower := strings.ToLower(srv.ID)
	srvNameLower := strings.ToLower(srv.Name)
	descLower := strings.ToLower(tool.Description)
	srvDescLower := strings.ToLower(srv.Description)
	propKeys := extractSchemaPropertyKeys(tool.InputSchema)
	propsJoined := strings.Join(propKeys, " ")

	nameTokens := tokenizeMCPQuery(tool.Name)
	score := 0.0

	if rawQueryLower != "" {
		if nameLower == rawQueryLower || srvIDLower+"/"+nameLower == rawQueryLower {
			score += 40
		} else if strings.Contains(nameLower, rawQueryLower) {
			score += 18
		} else if strings.Contains(descLower, rawQueryLower) {
			score += 10
		}
	}

	matchedTerms := 0
	for _, term := range queryTerms {
		termScore := 0.0
		if nameLower == term {
			termScore += 16
		} else if slices.Contains(nameTokens, term) {
			termScore += 10
		} else if strings.Contains(nameLower, term) {
			termScore += 7
		}
		if srvIDLower == term || srvNameLower == term {
			termScore += 7
		} else if strings.Contains(srvIDLower, term) || strings.Contains(srvNameLower, term) {
			termScore += 4
		}
		if strings.Contains(propsJoined, term) {
			termScore += 3.5
		}
		if strings.Contains(descLower, term) {
			termScore += 3
		}
		if strings.Contains(srvDescLower, term) {
			termScore += 1.5
		}
		if termScore > 0 {
			matchedTerms++
			score += termScore
		}
	}

	if matchedTerms == len(queryTerms) && len(queryTerms) > 1 {
		score += 6
	}
	return score
}
