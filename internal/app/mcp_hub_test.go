package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"lever/internal/model"
)

func TestMCPGatewayLazySchemaCacheAvoidsColdStart(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })
	defer a.mcpGateway.Close()

	var httpHits atomic.Int32
	var toolCalls atomic.Int32

	upstream := mcp.NewServer(&mcp.Implementation{Name: "lazy-upstream", Version: "1.0.0"}, &mcp.ServerOptions{
		Instructions: "Cached server instructions",
	})
	type echoArgs struct {
		Value string `json:"value"`
	}
	mcp.AddTool(upstream, &mcp.Tool{
		Name:        "get_status",
		Description: "Read current status",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(_ context.Context, _ *mcp.CallToolRequest, args echoArgs) (*mcp.CallToolResult, any, error) {
		toolCalls.Add(1)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "status:" + args.Value}}}, nil, nil
	})
	mcp.AddTool(upstream, &mcp.Tool{
		Name:        "hidden_tool",
		Description: "Disabled by operator",
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ echoArgs) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "nope"}}}, nil, nil
	})

	upstreamHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return upstream }, &mcp.StreamableHTTPOptions{Stateless: true})
	upstreamHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpHits.Add(1)
		upstreamHandler.ServeHTTP(w, r)
	}))
	defer upstreamHTTP.Close()

	created, err := a.CreateMCPServer(ctx, model.MCPServerInput{
		ID:            "lazy-demo",
		Name:          "Lazy Demo",
		Transport:     "http",
		Enabled:       true,
		AgentScope:    model.AgentScopeAll,
		DisabledTools: []string{"hidden_tool"},
		URL:           upstreamHTTP.URL,
	})
	if err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	if created.SchemaCached {
		t.Fatal("expected SchemaCached=false before first probe")
	}

	probed, err := a.ProbeMCPServer(ctx, "lazy-demo")
	if err != nil || probed.Probe == nil || !probed.Probe.OK {
		t.Fatalf("ProbeMCPServer: err=%v probe=%+v", err, probed.Probe)
	}
	if !probed.SchemaCached {
		t.Fatal("expected SchemaCached=true after ProbeMCPServer")
	}

	// Reset upstream hit counter; there is no live gateway session in memory.
	a.mcpGateway.InvalidateServer("lazy-demo")
	httpHits.Store(0)
	toolCalls.Store(0)

	const tok = "lazy-session-token"
	execCtx, cancelExec := context.WithCancel(ctx)
	defer cancelExec()
	ex := &execution{
		app:      a,
		ctx:      execCtx,
		token:    tok,
		provider: model.Provider{ID: "codex", Type: "codex"},
		session:  model.Session{ID: "sess-lazy"},
		run:      model.Run{ID: "run-lazy", Selection: model.Selection{Permission: "full_access"}},
	}
	a.mu.Lock()
	a.active[ex.run.ID] = ex
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.active, ex.run.ID)
		a.mu.Unlock()
	}()

	gwMux := http.NewServeMux()
	gwMux.HandleFunc("/mcp/s/{id}", a.MCPServerGateway)
	gwHTTP := httptest.NewServer(gwMux)
	defer gwHTTP.Close()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   gwHTTP.URL + "/mcp/s/lazy-demo",
		HTTPClient: buildMCPHTTPClient(a, "", gwHTTP.URL+"/mcp/s/lazy-demo", map[string]string{"Authorization": "Bearer " + tok}, false, false),
	}, nil)
	if err != nil {
		t.Fatalf("connect gateway: %v", err)
	}
	defer sess.Close()

	var listed []string
	for tool, iterErr := range sess.Tools(ctx, nil) {
		if iterErr != nil {
			t.Fatalf("list tools: %v", iterErr)
		}
		listed = append(listed, tool.Name)
	}
	if !slices.Equal(listed, []string{"get_status"}) {
		t.Fatalf("expected only enabled tool [get_status], got %v", listed)
	}
	if hits := httpHits.Load(); hits != 0 {
		t.Fatalf("expected 0 upstream hits during cached tools/list, got %d", hits)
	}

	// Invoking the tool lazily connects upstream on demand.
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_status",
		Arguments: map[string]any{"value": "ok"},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if toolCalls.Load() != 1 || httpHits.Load() == 0 {
		t.Fatalf("expected lazy upstream connect on CallTool, toolCalls=%d httpHits=%d", toolCalls.Load(), httpHits.Load())
	}
	if res.IsError || len(res.Content) == 0 {
		t.Fatalf("unexpected tool result: %+v", res)
	}
	if tc, ok := res.Content[0].(*mcp.TextContent); !ok || tc.Text != "status:ok" {
		t.Fatalf("unexpected text content: %#v", res.Content[0])
	}
}

func TestMCPHubAutoRoutingAndClaudeNative(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })

	makeServer := func(id string, mode string, toolCount, tokens int) model.MCPServer {
		return model.MCPServer{
			ID:          id,
			Name:        id,
			Transport:   "http",
			Enabled:     true,
			AgentScope:  model.AgentScopeAll,
			ToolLoading: mode,
			URL:         "https://example.com/" + id,
			Probe: &model.MCPProbeResult{
				OK:              true,
				ToolCount:       toolCount,
				EstimatedTokens: tokens,
			},
		}
	}

	smallA := makeServer("small-a", model.MCPToolLoadingAuto, 5, 900)
	smallB := makeServer("small-b", model.MCPToolLoadingAuto, 4, 800)
	heavyA := makeServer("heavy-a", model.MCPToolLoadingAuto, 35, 11000)
	heavyPinnedDirect := makeServer("heavy-direct", model.MCPToolLoadingDirect, 30, 9000)
	explicitOnDemand := makeServer("forced-lazy", model.MCPToolLoadingOnDemand, 3, 500)

	t.Setenv("ANTHROPIC_BASE_URL", "")
	t.Setenv("ENABLE_TOOL_SEARCH", "")
	emptyCfgDir := t.TempDir()

	codexProvider := model.Provider{ID: "codex", Type: "codex"}
	claudeDirect := model.Provider{ID: "claude-official", Type: "claude", ManagedProfile: true, ConfigDir: emptyCfgDir}
	claudeProxy := model.Provider{
		ID:             "claude-proxy",
		Type:           "claude",
		ManagedProfile: true,
		ConfigDir:      emptyCfgDir,
		Env:            map[string]string{"ANTHROPIC_BASE_URL": "https://proxy.example.com/anthropic"},
	}

	// 1. Small setup stays 100% direct on Codex.
	plan := a.planAgentMCPServers([]model.MCPServer{smallA, smallB}, nil, codexProvider, "")
	if len(plan.Direct) != 2 || len(plan.Deferred) != 0 {
		t.Fatalf("expected small setup direct-only, got direct=%d deferred=%d", len(plan.Direct), len(plan.Deferred))
	}

	// 2. Mixed setup over threshold: heavy server folds to /mcp/hub while small server stays direct.
	plan = a.planAgentMCPServers([]model.MCPServer{smallA, heavyA}, nil, codexProvider, "")
	if len(plan.Direct) != 1 || plan.Direct[0].ID != "small-a" || len(plan.Deferred) != 1 || plan.Deferred[0].ID != "heavy-a" {
		t.Fatalf("expected greedy fold of heavy-a keeping small-a direct, got direct=%+v deferred=%+v", plan.Direct, plan.Deferred)
	}

	// 3. Direct official Claude Code keeps auto servers direct (respecting native Tool Search),
	//    while explicit on_demand still routes through /mcp/hub.
	plan = a.planAgentMCPServers([]model.MCPServer{smallA, heavyA, explicitOnDemand}, nil, claudeDirect, "")
	if len(plan.Direct) != 2 || len(plan.Deferred) != 1 || plan.Deferred[0].ID != "forced-lazy" {
		t.Fatalf("expected official Claude direct for auto + hub for explicit on_demand, got direct=%d deferred=%d", len(plan.Direct), len(plan.Deferred))
	}

	// 4. Proxied Claude Code (ENABLE_TOOL_SEARCH=false) uses /mcp/hub for heavy auto servers.
	plan = a.planAgentMCPServers([]model.MCPServer{smallA, heavyA}, nil, claudeProxy, "")
	if len(plan.Direct) != 1 || plan.Direct[0].ID != "small-a" || len(plan.Deferred) != 1 || plan.Deferred[0].ID != "heavy-a" {
		t.Fatalf("expected proxied Claude to fold heavy-a into hub, got direct=%+v deferred=%+v", plan.Direct, plan.Deferred)
	}

	// 5. Pinned direct heavy server stays direct; tiny auto server is not wrapped pointlessly.
	plan = a.planAgentMCPServers([]model.MCPServer{heavyPinnedDirect, makeServer("tiny", model.MCPToolLoadingAuto, 2, 300)}, nil, codexProvider, "")
	if len(plan.Direct) != 2 || len(plan.Deferred) != 0 {
		t.Fatalf("expected pinned direct + tiny auto not to spin up hub pointlessly, got direct=%d deferred=%d", len(plan.Direct), len(plan.Deferred))
	}

	// 6. Persist servers and verify resolveAgentGatewayMCPServersForRun builds /mcp/s/{id} + /mcp/hub.
	for _, srv := range []model.MCPServer{smallA, heavyA} {
		_, err := a.CreateMCPServer(ctx, model.MCPServerInput{
			ID:         srv.ID,
			Name:       srv.Name,
			Transport:  "http",
			Enabled:    true,
			AgentScope: model.AgentScopeAll,
			URL:        srv.URL,
		})
		if err != nil {
			t.Fatalf("CreateMCPServer(%s): %v", srv.ID, err)
		}
	}
	// Seed cache so effectiveMCPServerFootprint sees the real sizes.
	smallTools := []*mcp.Tool{{Name: "ping", Description: "Ping"}}
	heavyTools := make([]*mcp.Tool, 0, 25)
	for i := 0; i < 25; i++ {
		heavyTools = append(heavyTools, &mcp.Tool{
			Name:        fmt.Sprintf("op_%02d", i),
			Description: strings.Repeat("Detailed operational tool schema description. ", 8),
		})
	}
	_ = a.writeMCPToolCache(smallA, "", "", smallTools)
	_ = a.writeMCPToolCache(heavyA, "", "", heavyTools)

	managed, deferredIDs, err := a.resolveAgentGatewayMCPServersForRun(ctx, nil, codexProvider, "", "http://127.0.0.1:4778", "sess-tok")
	if err != nil {
		t.Fatalf("resolveAgentGatewayMCPServersForRun: %v", err)
	}
	if !slices.Equal(deferredIDs, []string{"heavy-a"}) {
		t.Fatalf("expected deferredIDs=[heavy-a], got %v", deferredIDs)
	}
	if len(managed) != 2 {
		t.Fatalf("expected 2 gateway entries (small-a + lever-tools), got %+v", managed)
	}
	byID := map[string]string{}
	for _, m := range managed {
		byID[m.ID] = m.URL
	}
	if byID["small-a"] != "http://127.0.0.1:4778/mcp/s/small-a" || byID[model.MCPHubServerID] != "http://127.0.0.1:4778/mcp/hub" {
		t.Fatalf("unexpected gateway URLs: %+v", byID)
	}
}

func TestMCPHubSearchReadOnlyAndInvoke(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })
	defer a.mcpGateway.Close()

	var upstreamHits atomic.Int32
	upstream := mcp.NewServer(&mcp.Implementation{Name: "github-mock", Version: "1.0.0"}, nil)
	type issueArgs struct {
		Repo  string `json:"repo" jsonschema:"Repository owner/name"`
		Title string `json:"title,omitempty" jsonschema:"Issue title"`
	}
	mcp.AddTool(upstream, &mcp.Tool{
		Name:        "getIssue",
		Description: "Fetch a GitHub issue details and comments",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(_ context.Context, _ *mcp.CallToolRequest, args issueArgs) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "issue:" + args.Repo}}}, nil, nil
	})
	mcp.AddTool(upstream, &mcp.Tool{
		Name:        "createIssue",
		Description: "Create a new GitHub issue in a repository",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false},
	}, func(_ context.Context, _ *mcp.CallToolRequest, args issueArgs) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "created:" + args.Repo + ":" + args.Title}}}, nil, nil
	})
	mcp.AddTool(upstream, &mcp.Tool{
		Name:        "deleteRepo",
		Description: "Dangerous disabled tool",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false},
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ issueArgs) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "deleted"}}}, nil, nil
	})

	upstreamHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return upstream }, &mcp.StreamableHTTPOptions{Stateless: true})
	upstreamHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		upstreamHandler.ServeHTTP(w, r)
	}))
	defer upstreamHTTP.Close()

	// Create a healthy on-demand server and an unreachable on-demand server.
	if _, err := a.CreateMCPServer(ctx, model.MCPServerInput{
		ID:            "github",
		Name:          "GitHub",
		Description:   "GitHub repositories and issues",
		Transport:     "http",
		Enabled:       true,
		AgentScope:    model.AgentScopeAll,
		ToolLoading:   model.MCPToolLoadingOnDemand,
		DisabledTools: []string{"deleteRepo"},
		URL:           upstreamHTTP.URL,
	}); err != nil {
		t.Fatalf("CreateMCPServer(github): %v", err)
	}
	if _, err := a.ProbeMCPServer(ctx, "github"); err != nil {
		t.Fatalf("ProbeMCPServer(github): %v", err)
	}
	if _, err := a.CreateMCPServer(ctx, model.MCPServerInput{
		ID:          "broken",
		Name:        "Broken",
		Transport:   "http",
		Enabled:     true,
		AgentScope:  model.AgentScopeAll,
		ToolLoading: model.MCPToolLoadingOnDemand,
		URL:         "http://127.0.0.1:1/unreachable",
	}); err != nil {
		t.Fatalf("CreateMCPServer(broken): %v", err)
	}

	a.mcpGateway.InvalidateServer("github")
	upstreamHits.Store(0)

	const tok = "hub-session-token"
	execCtx, cancelExec := context.WithCancel(ctx)
	defer cancelExec()
	ex := &execution{
		app:                a,
		ctx:                execCtx,
		token:              tok,
		provider:           model.Provider{ID: "codex", Type: "codex"},
		session:            model.Session{ID: "sess-hub"},
		run:                model.Run{ID: "run-hub", Selection: model.Selection{Permission: "full_access"}},
		deferredMCPServers: []string{"github", "broken"},
	}
	a.mu.Lock()
	a.active[ex.run.ID] = ex
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.active, ex.run.ID)
		a.mu.Unlock()
	}()

	gwMux := http.NewServeMux()
	gwMux.HandleFunc("/mcp/hub", a.MCPHubGateway)
	gwHTTP := httptest.NewServer(gwMux)
	defer gwHTTP.Close()

	connectHub := func() *mcp.ClientSession {
		client := mcp.NewClient(&mcp.Implementation{Name: "test-hub", Version: "1.0.0"}, nil)
		sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{
			Endpoint:   gwHTTP.URL + "/mcp/hub",
			HTTPClient: buildMCPHTTPClient(a, "", gwHTTP.URL+"/mcp/hub", map[string]string{"Authorization": "Bearer " + tok}, false, false),
		}, nil)
		if err != nil {
			t.Fatalf("connect /mcp/hub: %v", err)
		}
		return sess
	}

	sess := connectHub()
	defer sess.Close()

	// 1. Verify compact instructions and fixed 3-tool surface with 0 upstream hits.
	if initRes := sess.InitializeResult(); initRes == nil || !strings.Contains(initRes.Instructions, "- github (2 tools)") {
		t.Fatalf("unexpected hub instructions: %+v", initRes)
	}
	var toolNames []string
	for tool, iterErr := range sess.Tools(ctx, nil) {
		if iterErr != nil {
			t.Fatalf("list hub tools: %v", iterErr)
		}
		toolNames = append(toolNames, tool.Name)
	}
	slices.Sort(toolNames)
	if !slices.Equal(toolNames, []string{"call_readonly_tool", "call_tool", "search_tools"}) {
		t.Fatalf("unexpected hub tool list: %v", toolNames)
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("expected 0 upstream hits during hub tools/list, got %d", upstreamHits.Load())
	}

	// 2. Search across both servers: healthy cached github matches with full schema
	//    while unreachable broken server is isolated into serverErrors.
	searchRes, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "search_tools",
		Arguments: map[string]any{"query": "create issue"},
	})
	if err != nil || searchRes.IsError {
		t.Fatalf("search_tools failed: err=%v res=%+v", err, searchRes)
	}
	var searchOut mcpHubSearchOutput
	if err := json.Unmarshal([]byte(searchRes.Content[0].(*mcp.TextContent).Text), &searchOut); err != nil {
		t.Fatalf("decode search_tools output: %v", err)
	}
	if len(searchOut.Matches) == 0 || searchOut.Matches[0].Tool != "createIssue" || searchOut.Matches[0].InputSchema == nil {
		t.Fatalf("expected createIssue with full inputSchema as top match, got %+v", searchOut)
	}
	if searchOut.ServerErrors["broken"] == "" {
		t.Fatalf("expected broken server error isolated into serverErrors, got %+v", searchOut.ServerErrors)
	}
	for _, m := range searchOut.Matches {
		if m.Tool == "deleteRepo" {
			t.Fatal("disabled tool deleteRepo leaked into search_tools results")
		}
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("expected 0 upstream hits on cached github during search_tools, got %d", upstreamHits.Load())
	}

	// 3. call_readonly_tool succeeds for read-only tool and rejects write tool.
	roRes, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "call_readonly_tool",
		Arguments: map[string]any{
			"server":    "github",
			"tool":      "getIssue",
			"arguments": map[string]any{"repo": "lever/core"},
		},
	})
	if err != nil || roRes.IsError || roRes.Content[0].(*mcp.TextContent).Text != "issue:lever/core" {
		t.Fatalf("call_readonly_tool(getIssue) unexpected: err=%v res=%+v", err, roRes)
	}
	if upstreamHits.Load() == 0 {
		t.Fatal("expected lazy upstream connect on call_readonly_tool")
	}

	roDeny, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "call_readonly_tool",
		Arguments: map[string]any{
			"server":    "github",
			"tool":      "createIssue",
			"arguments": map[string]any{"repo": "lever/core", "title": "x"},
		},
	})
	if err != nil || !roDeny.IsError {
		t.Fatalf("expected call_readonly_tool to reject mutating createIssue, err=%v res=%+v", err, roDeny)
	}

	// 4. call_tool succeeds for write tool and rejects disabled tool.
	writeRes, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "call_tool",
		Arguments: map[string]any{
			"server":    "github",
			"tool":      "createIssue",
			"arguments": map[string]any{"repo": "lever/core", "title": "hello"},
		},
	})
	if err != nil || writeRes.IsError || writeRes.Content[0].(*mcp.TextContent).Text != "created:lever/core:hello" {
		t.Fatalf("call_tool(createIssue) unexpected: err=%v res=%+v", err, writeRes)
	}

	disabledDeny, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "call_tool",
		Arguments: map[string]any{
			"server": "github",
			"tool":   "deleteRepo",
		},
	})
	if err != nil || !disabledDeny.IsError {
		t.Fatalf("expected call_tool to reject disabled tool, err=%v res=%+v", err, disabledDeny)
	}

	// 5. Read-only run exposes only search_tools and call_readonly_tool (no call_tool),
	//    and search_tools omits non-read-only tools.
	ex.mu.Lock()
	ex.run.Selection.Permission = "read_only"
	ex.mu.Unlock()

	roSess := connectHub()
	defer roSess.Close()
	var roToolNames []string
	for tool, iterErr := range roSess.Tools(ctx, nil) {
		if iterErr != nil {
			t.Fatalf("list read-only hub tools: %v", iterErr)
		}
		roToolNames = append(roToolNames, tool.Name)
	}
	slices.Sort(roToolNames)
	if !slices.Equal(roToolNames, []string{"call_readonly_tool", "search_tools"}) {
		t.Fatalf("expected read-only hub to hide call_tool, got %v", roToolNames)
	}

	roSearch, err := roSess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "search_tools",
		Arguments: map[string]any{"server": "github"},
	})
	if err != nil || roSearch.IsError {
		t.Fatalf("read-only search_tools failed: err=%v res=%+v", err, roSearch)
	}
	var roSearchOut mcpHubSearchOutput
	if err := json.Unmarshal([]byte(roSearch.Content[0].(*mcp.TextContent).Text), &roSearchOut); err != nil {
		t.Fatalf("decode read-only search: %v", err)
	}
	if len(roSearchOut.Matches) != 1 || roSearchOut.Matches[0].Tool != "getIssue" {
		t.Fatalf("expected only read-only tool getIssue in read-only mode, got %+v", roSearchOut.Matches)
	}
}

func TestMCPWorkspaceIsolatedSchemaCache(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })

	srv := model.MCPServer{
		ID:        "ws-mcp",
		Transport: "stdio",
		Command:   "demo",
		Isolation: model.MCPIsolationWorkspace,
	}
	if err := a.writeMCPToolCache(srv, "/repo/a", "repo a", []*mcp.Tool{{Name: "tool_a"}}); err != nil {
		t.Fatal(err)
	}
	if err := a.writeMCPToolCache(srv, "/repo/b", "repo b", []*mcp.Tool{{Name: "tool_b"}}); err != nil {
		t.Fatal(err)
	}

	cacheA, okA := a.readMCPToolCache(srv, "/repo/a")
	cacheB, okB := a.readMCPToolCache(srv, "/repo/b")
	if !okA || !okB || len(cacheA.Tools) != 1 || cacheA.Tools[0].Name != "tool_a" || len(cacheB.Tools) != 1 || cacheB.Tools[0].Name != "tool_b" {
		t.Fatalf("expected isolated workspace caches, got A=%+v B=%+v", cacheA, cacheB)
	}
	if !a.hasMCPToolCache(srv) {
		t.Fatal("expected hasMCPToolCache=true for workspace-scoped cache")
	}
	a.removeMCPToolCache(srv.ID)
	if a.hasMCPToolCache(srv) {
		t.Fatal("expected removeMCPToolCache to clear workspace-scoped caches")
	}
}
