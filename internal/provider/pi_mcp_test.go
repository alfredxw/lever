package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPiMCPFallbackProtocols(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for the Pi extension")
	}
	const latest = "2026-07-28"
	const legacy = "2025-06-18"
	var calls, failedAttempts atomic.Int32
	handler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		version := latest
		if r.URL.Path == "/mcp/s/old" {
			version = legacy
		}
		srv := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, &mcp.ServerOptions{SupportedProtocolVersions: []string{version}})
		tool := &mcp.Tool{
			Name:        "echo",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","x-mcp-header":"Text"}}}`),
		}
		srv.AddTool(tool, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			calls.Add(1)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: r.Header.Get("MCP-Protocol-Version")}}}, nil
		})
		return srv
	}, &mcp.StreamableHTTPOptions{Stateless: true})
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			http.Error(w, "unauthorized", 401)
			return
		}
		if calls.Load() == 2 {
			failedAttempts.Add(1)
			http.Error(w, "Unsupported protocol version", http.StatusBadRequest)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer host.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "--input-type=module", "-e", `
 import register from './pi_mcp.mjs';
 import assert from 'node:assert/strict';
 const tools = new Map();
 await register({registerTool(tool){ tools.set(tool.name, tool) }, on(){}});
 for (const [server, version] of [['old','2025-06-18'],['lever','2026-07-28']]) {
   const tool = tools.get('mcp__'+server+'__echo');
   assert.ok(tool, server);
   const result = await tool.execute('id', {text:'测试'});
   assert.equal(result.content[0].text, version);
 }
 await assert.rejects(tools.get('mcp__lever__echo').execute('id', {}), /Unsupported protocol version/);
 `)
	cmd.Env = []string{
		"LEVER_PI_BRIDGE=fixture",
		"LEVER_MCP_TOKEN=fixture",
		"LEVER_MCP_URL=" + host.URL + "/mcp",
		`LEVER_PI_MCP_GATEWAYS=[{"id":"old","url":"` + host.URL + `/mcp/s/old"}]`,
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if failedAttempts.Load() != 1 {
		t.Fatalf("expected one failed request, got %d", failedAttempts.Load())
	}
	if calls.Load() != 2 {
		t.Fatalf("got %d calls", calls.Load())
	}
}
