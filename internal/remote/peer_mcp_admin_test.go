package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"lever/internal/model"
	p "lever/internal/remoteproto"
)

func TestPeerAdminMCPServerOperationsAndAccessControl(t *testing.T) {
	// Workspace-only actor must be forbidden from admin MCP mutations.
	wsHost, wsActor, _ := setupPeerTestHost(t, p.AccessWorkspace)
	callPeer(t, wsHost, wsActor, http.MethodPatch, "/peer/v1/mcp-servers/demo/enabled", map[string]bool{"enabled": false}, http.StatusForbidden)
	callPeer(t, wsHost, wsActor, http.MethodPatch, "/peer/v1/mcp-servers/demo/tool-loading", map[string]string{"toolLoading": model.MCPToolLoadingOnDemand}, http.StatusForbidden)
	callPeer(t, wsHost, wsActor, http.MethodPatch, "/peer/v1/mcp-servers/demo/disabled-tools", map[string][]string{"disabledTools": {"ping"}}, http.StatusForbidden)
	callPeer(t, wsHost, wsActor, http.MethodPost, "/peer/v1/mcp-servers/demo/probe", map[string]any{}, http.StatusForbidden)

	h, actor, _ := setupPeerTestHost(t, p.AccessAdmin)

	mcpSrv := mcp.NewServer(&mcp.Implementation{Name: "peer-demo", Version: "1.0.0"}, nil)
	mcp.AddTool(mcpSrv, &mcp.Tool{Name: "ping", Description: "Ping"}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpSrv }, &mcp.StreamableHTTPOptions{Stateless: true})
	ts := httptest.NewServer(handler)
	defer ts.Close()

	if _, err := h.App.CreateMCPServer(t.Context(), model.MCPServerInput{
		ID:        "remote-demo",
		Name:      "Remote Demo",
		Transport: "http",
		Enabled:   true,
		URL:       ts.URL,
	}); err != nil {
		t.Fatal(err)
	}

	// Remote admin can probe, reconnect, toggle enabled, and switch scope.
	var probed model.MCPServer
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodPost, "/peer/v1/mcp-servers/remote-demo/probe", map[string]any{}, http.StatusOK), &probed); err != nil {
		t.Fatal(err)
	}
	if probed.Probe == nil || !probed.Probe.OK || probed.Probe.ToolCount != 1 {
		t.Fatalf("unexpected remote probe: %+v", probed.Probe)
	}

	var reconnected model.MCPServer
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodPost, "/peer/v1/mcp-servers/remote-demo/reconnect", map[string]any{}, http.StatusOK), &reconnected); err != nil {
		t.Fatal(err)
	}
	if reconnected.RuntimeStatus != "ready" {
		t.Fatalf("expected runtimeStatus=ready after reconnect, got %q", reconnected.RuntimeStatus)
	}

	var scoped model.MCPServer
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodPatch, "/peer/v1/mcp-servers/remote-demo/scope", map[string]string{"agentScope": model.AgentScopeAll}, http.StatusOK), &scoped); err != nil {
		t.Fatal(err)
	}
	if scoped.AgentScope != model.AgentScopeAll {
		t.Fatalf("expected agentScope=all, got %q", scoped.AgentScope)
	}

	var loading model.MCPServer
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodPatch, "/peer/v1/mcp-servers/remote-demo/tool-loading", map[string]string{"toolLoading": model.MCPToolLoadingOnDemand}, http.StatusOK), &loading); err != nil {
		t.Fatal(err)
	}
	if loading.ToolLoading != model.MCPToolLoadingOnDemand {
		t.Fatalf("expected toolLoading=on_demand, got %q", loading.ToolLoading)
	}

	var disabled model.MCPServer
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodPatch, "/peer/v1/mcp-servers/remote-demo/disabled-tools", map[string][]string{"disabledTools": {"ping"}}, http.StatusOK), &disabled); err != nil {
		t.Fatal(err)
	}
	if len(disabled.DisabledTools) != 1 || disabled.DisabledTools[0] != "ping" {
		t.Fatalf("expected disabledTools=[ping], got %v", disabled.DisabledTools)
	}

	var toggled model.MCPServer
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodPatch, "/peer/v1/mcp-servers/remote-demo/enabled", map[string]bool{"enabled": false}, http.StatusOK), &toggled); err != nil {
		t.Fatal(err)
	}
	if toggled.Enabled {
		t.Fatal("expected enabled=false after remote PATCH")
	}

	var loggedOut model.MCPServer
	if err := json.Unmarshal(callPeer(t, h, actor, http.MethodDelete, "/peer/v1/mcp-servers/remote-demo/oauth", nil, http.StatusOK), &loggedOut); err != nil {
		t.Fatal(err)
	}
	if loggedOut.ID != "remote-demo" {
		t.Fatalf("unexpected logout response: %+v", loggedOut)
	}
}
