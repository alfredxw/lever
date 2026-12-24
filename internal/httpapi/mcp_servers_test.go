package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"lever/internal/model"
)

func TestMCPServersControlPlaneCRUDProbeSecretsAndClaudeChrome(t *testing.T) {
	f := newFixture(t)

	// Empty list initially.
	var list []model.MCPServer
	f.request("GET", "/mcp-servers", nil, 200, &list)
	if len(list) != 0 {
		t.Fatalf("expected empty list initially, got %+v", list)
	}

	// Reserved "lever" ID is rejected.
	f.request("POST", "/mcp-servers", model.MCPServerInput{
		ID: "lever", Name: "Reserved", Transport: "stdio", Enabled: true, Command: "echo",
	}, 400, nil)

	// Start an in-process Streamable HTTP MCP server requiring an Authorization header.
	const secretToken = "Bearer super-secret-mcp-token-98765"
	mcpSrv := mcp.NewServer(&mcp.Implementation{Name: "demo-ext", Version: "1.0.0"}, nil)
	type navArgs struct {
		URL string `json:"url"`
	}
	mcp.AddTool(mcpSrv, &mcp.Tool{Name: "open_page", Description: "Open a URL in Chrome"}, func(_ context.Context, _ *mcp.CallToolRequest, args navArgs) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: args.URL}}}, nil, nil
	})
	streamHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpSrv }, &mcp.StreamableHTTPOptions{Stateless: true})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != secretToken {
			http.Error(w, "unauthorized for "+r.Header.Get("Authorization"), http.StatusUnauthorized)
			return
		}
		streamHandler.ServeHTTP(w, r)
	}))
	defer ts.Close()

	// Dry-run pre-save probe succeeds without ID/name and persists nothing.
	var dryProbe model.MCPProbeResult
	f.request("POST", "/mcp-servers/probe", model.MCPServerInput{
		Transport:     "http",
		URL:           ts.URL,
		SecretHeaders: map[string]string{"Authorization": secretToken},
	}, 200, &dryProbe)
	if !dryProbe.OK || dryProbe.ToolCount != 1 || dryProbe.EstimatedTokens <= 0 {
		t.Fatalf("unexpected dry-run probe result: %+v", dryProbe)
	}
	f.request("GET", "/mcp-servers", nil, 200, &list)
	if len(list) != 0 {
		t.Fatalf("dry-run probe should not persist servers, got %+v", list)
	}

	// Dry-run probe scrubs wrong secret from returned error.
	var badDryProbe model.MCPProbeResult
	f.request("POST", "/mcp-servers/probe", model.MCPServerInput{
		Transport:     "http",
		URL:           ts.URL,
		SecretHeaders: map[string]string{"Authorization": "Bearer leaked-dry-run-secret"},
	}, 200, &badDryProbe)
	if badDryProbe.OK || strings.Contains(badDryProbe.Error, "leaked-dry-run-secret") {
		t.Fatalf("expected scrubbed failed dry-run probe, got %+v", badDryProbe)
	}

	// Create HTTP MCP server with secret header.
	var created model.MCPServer
	f.request("POST", "/mcp-servers", model.MCPServerInput{
		ID:            "demo-http",
		Name:          "Demo HTTP",
		Transport:     "http",
		Enabled:       true,
		URL:           ts.URL,
		Headers:       map[string]string{"X-Client": "lever"},
		SecretHeaders: map[string]string{"Authorization": secretToken},
	}, 200, &created)
	if created.ID != "demo-http" || !slices.Equal(created.SecretHeaderKeys, []string{"Authorization"}) {
		t.Fatalf("unexpected created server: %+v", created)
	}

	// Dry-run probe during edit reuses saved secret when host matches.
	var editDryProbe model.MCPProbeResult
	f.request("POST", "/mcp-servers/probe?existingId=demo-http", model.MCPServerInput{
		ID:        "demo-http",
		Name:      "Demo HTTP",
		Transport: "http",
		URL:       ts.URL,
		Headers:   map[string]string{"X-Client": "lever"},
	}, 200, &editDryProbe)
	if !editDryProbe.OK || editDryProbe.ToolCount != 1 {
		t.Fatalf("expected edit dry-run probe to reuse saved secret, got %+v", editDryProbe)
	}

	// Duplicate ID returns 409 Conflict.
	f.request("POST", "/mcp-servers", model.MCPServerInput{
		ID: "demo-http", Name: "Dup", Transport: "http", Enabled: true, URL: ts.URL,
	}, 409, nil)

	// Verify secret is never stored in SQLite and is saved in a 0600 file.
	var rawRow string
	if err := f.a.Store.ReadDB().QueryRow("SELECT data FROM mcp_servers WHERE id=?", "demo-http").Scan(&rawRow); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rawRow, secretToken) {
		t.Fatalf("secret leaked into SQLite row: %s", rawRow)
	}
	secretFile := filepath.Join(f.a.Store.Dir, "secrets", "mcp.vault")
	info, err := os.Stat(secretFile)
	if err != nil {
		t.Fatalf("expected encrypted secret vault at %s: %v", secretFile, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("secret vault mode = %o, want 0600", info.Mode().Perm())
	}
	vaultBytes, err := os.ReadFile(secretFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(vaultBytes), secretToken) {
		t.Fatalf("plaintext secret leaked into encrypted vault file")
	}

	// On-demand probe succeeds using resolved secret header.
	var probed model.MCPServer
	f.request("POST", "/mcp-servers/demo-http/probe", map[string]any{}, 200, &probed)
	if probed.Probe == nil || !probed.Probe.OK || probed.Probe.ToolCount != 1 || probed.Probe.EstimatedTokens <= 0 {
		t.Fatalf("unexpected probe result: %+v", probed.Probe)
	}
	if len(probed.Probe.Tools) != 1 || probed.Probe.Tools[0].Name != "open_page" {
		t.Fatalf("unexpected probed tools: %+v", probed.Probe.Tools)
	}

	// Update name without re-sending secret: secret AND probe are preserved.
	var updated model.MCPServer
	f.request("PUT", "/mcp-servers/demo-http", model.MCPServerInput{
		ID:        "demo-http",
		Name:      "Demo HTTP Renamed",
		Transport: "http",
		Enabled:   true,
		URL:       ts.URL,
		Headers:   map[string]string{"X-Client": "lever"},
	}, 200, &updated)
	if updated.Name != "Demo HTTP Renamed" || !slices.Equal(updated.SecretHeaderKeys, []string{"Authorization"}) {
		t.Fatalf("secret was not preserved on update: %+v", updated)
	}
	if updated.Probe == nil || !updated.Probe.OK {
		t.Fatalf("probe should be preserved when connection is unchanged: %+v", updated.Probe)
	}

	// Update with a wrong secret and probe: error must scrub secret value.
	const wrongSecret = "Bearer leaked-wrong-secret-xyz"
	updated = model.MCPServer{}
	f.request("PUT", "/mcp-servers/demo-http", model.MCPServerInput{
		ID:            "demo-http",
		Name:          "Demo HTTP Renamed",
		Transport:     "http",
		Enabled:       true,
		URL:           ts.URL,
		SecretHeaders: map[string]string{"Authorization": wrongSecret},
	}, 200, &updated)
	if updated.Probe != nil {
		t.Fatalf("expected stale probe cleared on secret change, got %+v", updated.Probe)
	}
	probed = model.MCPServer{}
	f.request("POST", "/mcp-servers/demo-http/probe", map[string]any{}, 200, &probed)
	if probed.Probe == nil || probed.Probe.OK {
		t.Fatalf("expected failed probe with wrong secret, got %+v", probed.Probe)
	}
	if strings.Contains(probed.Probe.Error, wrongSecret) {
		t.Fatalf("wrong secret leaked into probe error: %s", probed.Probe.Error)
	}

	// Clear secret removes the 0600 file.
	updated = model.MCPServer{}
	f.request("PUT", "/mcp-servers/demo-http", model.MCPServerInput{
		ID:           "demo-http",
		Name:         "Demo HTTP Renamed",
		Transport:    "http",
		Enabled:      true,
		URL:          ts.URL,
		ClearSecrets: []string{"Authorization"},
	}, 200, &updated)
	if len(updated.SecretHeaderKeys) != 0 {
		t.Fatalf("expected secret cleared, got %v", updated.SecretHeaderKeys)
	}
	if _, err := os.Stat(secretFile); !os.IsNotExist(err) {
		t.Fatalf("expected empty secret file deleted, stat err=%v", err)
	}

	// Toggle global enabled state and agentScope (including preservation across PUT).
	if created.AgentScope != model.AgentScopeSelected {
		t.Fatalf("expected custom MCP server to default to selected scope, got %q", created.AgentScope)
	}
	f.request("PATCH", "/mcp-servers/demo-http/scope", map[string]string{"agentScope": "invalid"}, 400, nil)
	updated = model.MCPServer{}
	f.request("PATCH", "/mcp-servers/demo-http/scope", map[string]string{"agentScope": model.AgentScopeAll}, 200, &updated)
	if updated.AgentScope != model.AgentScopeAll {
		t.Fatalf("expected agentScope=all after PATCH, got %+v", updated)
	}
	// PUT omitting agentScope preserves existing "all" scope.
	preserved := model.MCPServer{}
	f.request("PUT", "/mcp-servers/demo-http", model.MCPServerInput{
		ID:        "demo-http",
		Name:      "Demo HTTP Kept Scope",
		Transport: "http",
		Enabled:   true,
		URL:       ts.URL,
		Headers:   map[string]string{"X-Client": "lever"},
	}, 200, &preserved)
	if preserved.AgentScope != model.AgentScopeAll || preserved.ToolLoading != model.MCPToolLoadingAuto {
		t.Fatalf("expected agentScope=all and toolLoading=auto preserved on PUT, got %+v", preserved)
	}
	f.request("PATCH", "/mcp-servers/demo-http/tool-loading", map[string]string{"toolLoading": "bogus"}, 400, nil)
	updated = model.MCPServer{}
	f.request("PATCH", "/mcp-servers/demo-http/tool-loading", map[string]string{"toolLoading": model.MCPToolLoadingOnDemand}, 200, &updated)
	if updated.ToolLoading != model.MCPToolLoadingOnDemand {
		t.Fatalf("expected toolLoading=on_demand after PATCH, got %+v", updated)
	}
	updated = model.MCPServer{}
	f.request("PATCH", "/mcp-servers/demo-http/disabled-tools", map[string][]string{"disabledTools": {"ping"}}, 200, &updated)
	if !slices.Equal(updated.DisabledTools, []string{"ping"}) {
		t.Fatalf("expected disabledTools=[ping] after PATCH, got %+v", updated.DisabledTools)
	}
	// Reject creating reserved built-in hub server ID.
	f.request("POST", "/mcp-servers", model.MCPServerInput{
		ID:        model.MCPHubServerID,
		Name:      "Reserved Hub",
		Transport: "http",
		Enabled:   true,
		URL:       ts.URL,
	}, 400, nil)
	updated = model.MCPServer{}
	f.request("PATCH", "/mcp-servers/demo-http/enabled", map[string]bool{"enabled": false}, 200, &updated)
	if updated.Enabled || updated.AgentScope != model.AgentScopeAll {
		t.Fatalf("expected server disabled with preserved scope=all, got %+v", updated)
	}

	// Attach to an Agent, then delete server and verify Agent profile is pruned.
	agent := f.agent("codex")
	agent.Profile.MCPServers = []string{"demo-http", "DEMO-HTTP"}
	f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
	if !slices.Equal(agent.Profile.MCPServers, []string{"demo-http"}) {
		t.Fatalf("expected normalized deduplicated mcpServers, got %v", agent.Profile.MCPServers)
	}

	// Reject attaching reserved "lever" ID to Agent.
	badAgent := agent
	badAgent.Profile.MCPServers = []string{"lever"}
	f.request("PUT", "/agents/"+agent.ID, badAgent, 400, nil)

	f.request("DELETE", "/mcp-servers/demo-http", nil, 200, nil)
	var ov model.Overview
	f.request("GET", "/overview", nil, 200, &ov)
	idx := slices.IndexFunc(ov.Agents, func(a model.Agent) bool { return a.ID == agent.ID })
	if idx < 0 || len(ov.Agents[idx].Profile.MCPServers) != 0 {
		t.Fatalf("expected deleted MCP server pruned from agent profile, got %+v", ov.Agents[idx].Profile.MCPServers)
	}

	// Claude provider supports toggling Chrome in-place; Codex rejects it.
	var providers []model.ProviderInfo
	f.request("GET", "/providers", nil, 200, &providers)
	var claudeCfg, codexCfg model.Provider
	for _, p := range providers {
		if p.ID == "claude" {
			claudeCfg = p.Provider
		}
		if p.ID == "codex" {
			codexCfg = p.Provider
		}
	}
	claudeCfg.Chrome = true
	var savedClaude model.Provider
	f.request("POST", "/providers", claudeCfg, 200, &savedClaude)
	if !savedClaude.Chrome {
		t.Fatal("expected claude.chrome = true")
	}
	codexCfg.Chrome = true
	f.request("POST", "/providers", codexCfg, 400, nil)
}

func TestBrowserExtensionTokenWriteOnly(t *testing.T) {
	f := newFixture(t)
	const path = "/automation/browser-cli/token"
	f.request("PUT", path, map[string]string{}, 400, nil)
	f.request("PUT", path, map[string]string{"token": "bad\nvalue"}, 400, nil)
	for _, token := range []string{"PLAYWRIGHT_MCP_EXTENSION_TOKEN=test-private-browser-value", ""} {
		var response map[string]bool
		f.request("PUT", path, map[string]string{"token": token}, 200, &response)
		var env model.AutomationEnvironment
		f.request("GET", "/automation/environment", nil, 200, &env)
		if response["saved"] != (token != "") || env.BrowserTokenSaved != (token != "") {
			t.Fatal("unexpected token status")
		}
	}
}
