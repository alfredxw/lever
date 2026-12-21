package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"lever/internal/model"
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

func TestPiMCPTokenFileDeliveryAndUnlink(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for the Pi extension")
	}

	const secret = "pi-file-secret-token"
	handler := mcp.NewStreamableHTTPHandler(func(_ *http.Request) *mcp.Server {
		srv := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
		srv.AddTool(&mcp.Tool{
			Name:        "ping",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil
		})
		return srv
	}, &mcp.StreamableHTTPOptions{Stateless: true})
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer host.Close()

	dataDir := t.TempDir()
	dir, env, err := preparePiMCP(Input{
		Assets:       t.TempDir(),
		LeverDataDir: dataDir,
		MCPURL:       host.URL + "/mcp",
		MCPToken:     secret,
		Provider:     model.Provider{ID: "pi", Type: "pi"},
	})
	if err != nil || dir == "" {
		t.Fatalf("preparePiMCP failed: dir=%q err=%v", dir, err)
	}
	defer os.RemoveAll(dir)

	// Verify LEVER_MCP_TOKEN is NOT passed in env, and LEVER_MCP_TOKEN_FILE points to a 0600 file.
	var tokenFile string
	for _, entry := range env {
		k, v, _ := strings.Cut(entry, "=")
		if k == mcpTokenEnv {
			t.Fatalf("preparePiMCP must not expose %s in process env", mcpTokenEnv)
		}
		if k == mcpTokenFileEnv {
			tokenFile = v
		}
	}
	if tokenFile == "" {
		t.Fatalf("preparePiMCP did not set %s in env: %v", mcpTokenFileEnv, env)
	}
	info, err := os.Stat(tokenFile)
	if err != nil {
		t.Fatalf("token file missing: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode = %o, want 0600", info.Mode().Perm())
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	script := `
import register from './pi_mcp.mjs';
import assert from 'node:assert/strict';
const tools = new Map();
await register({registerTool(tool){ tools.set(tool.name, tool) }, on(){}});
assert.equal(process.env.LEVER_MCP_TOKEN, undefined);
assert.equal(process.env.LEVER_MCP_TOKEN_FILE, undefined);
const tool = tools.get('mcp__lever__ping');
assert.ok(tool, 'ping tool missing');
const res = await tool.execute('id', {});
assert.equal(res.content[0].text, 'pong');
`
	cmd := exec.CommandContext(ctx, node, "--input-type=module", "-e", script)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	// pi_mcp.mjs must unlink the token file immediately upon reading it.
	if _, err := os.Stat(tokenFile); !os.IsNotExist(err) {
		t.Fatalf("expected token file %q to be unlinked after registration, stat err=%v", tokenFile, err)
	}

	// piLeverCLI returns CLI prompt when endpoint is available without injecting LEVER_DATA_DIR/LEVER_EXECUTION_TOKEN.
	prompt := piLeverCLI(Input{MCPURL: host.URL + "/mcp", ContextToken: "ctx-tok"})
	if !strings.Contains(prompt, "context find") || !strings.Contains(prompt, "context read") {
		t.Fatalf("unexpected piLeverCLI prompt: %q", prompt)
	}
	if empty := piLeverCLI(Input{}); empty != "" {
		t.Fatalf("expected empty piLeverCLI prompt without endpoint, got %q", empty)
	}
	_ = filepath.Clean(dir)
}
