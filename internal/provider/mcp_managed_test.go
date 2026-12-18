package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"lever/internal/model"
)

type askRecordingSink struct {
	*recordingSink
	asks   atomic.Int32
	last   model.Request
	answer func(model.Request) model.Answer
}

func (s *askRecordingSink) Ask(_ context.Context, req model.Request) (model.Answer, error) {
	s.asks.Add(1)
	s.last = req
	return s.answer(req), nil
}

func TestClaudeElicitationSessionGrantCacheAndChromeFlag(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires POSIX sh")
	}
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	mcpFile := filepath.Join(dir, "mcp.json")
	script := filepath.Join(dir, "fake-claude.sh")
	body := `#!/bin/sh
printf '%s\n' "$@" > "` + argsFile + `"
prev=""
for a in "$@"; do
  if [ "$prev" = "--mcp-config" ]; then
    cp "$a" "` + mcpFile + `"
  fi
  prev="$a"
done
while IFS= read -r line; do
  case "$line" in
    *'"subtype":"initialize"'*)
      req_id=$(printf '%s\n' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"commands":[]}}}\n' "$req_id"
      ;;
    *'"type":"user"'*)
      uid=$(printf '%s\n' "$line" | sed -n 's/.*"uuid":"\([^"]*\)".*/\1/p')
      printf '{"type":"system","subtype":"init","session_id":"claude-sess-1"}\n'
      printf '{"type":"user","uuid":"%s","isReplay":true,"message":{"role":"user","content":"open safari"}}\n' "$uid"
      printf '{"type":"control_request","request_id":"el-1","request":{"subtype":"elicitation","mode":"form","server_name":"cua-driver","message":"Allow control of Safari?","requested_schema":{"type":"object","properties":{}}}}\n'
      ;;
    *'"request_id":"el-1"'*)
      printf '{"type":"control_request","request_id":"el-2","request":{"subtype":"elicitation","mode":"form","server_name":"cua-driver","message":"Allow control of Safari?","requested_schema":{"type":"object","properties":{}}}}\n'
      ;;
    *'"request_id":"el-2"'*)
      printf '{"type":"control_request","request_id":"el-3","request":{"subtype":"elicitation","mode":"form","server_name":"cua-driver","message":"Allow control of Notes?","requested_schema":{"type":"object","properties":{}}}}\n'
      ;;
    *'"request_id":"el-3"'*)
      printf '{"type":"control_request","request_id":"el-4","request":{"subtype":"elicitation","mode":"form","server_name":"lever","message":"Confirm delete?","requested_schema":{"type":"object","properties":{}}}}\n'
      ;;
    *'"request_id":"el-4"'*)
      printf '{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"claude-sess-1"}\n'
      exit 0
      ;;
  esac
done
`
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	var seen []model.Request
	sink := &askRecordingSink{
		recordingSink: newRecordingSink(),
		answer: func(req model.Request) model.Answer {
			seen = append(seen, req)
			if len(seen) == 1 {
				return model.Answer{Allow: true, OptionID: elicitOptAcceptSession}
			}
			return model.Answer{Allow: true, OptionID: elicitOptAccept}
		},
	}
	in := Input{
		RunID:    "run-1",
		Text:     "open safari",
		Assets:   filepath.Join(dir, "assets"),
		Provider: model.Provider{ID: "claude", Type: "claude", Command: script, Chrome: true},
		Session: model.Session{
			ID:        "sess-1",
			Scope:     model.Scope{Roots: []model.Root{{ID: "r1", Path: dir}}, PrimaryRootID: "r1"},
			Selection: model.Selection{Provider: "claude", Permission: "auto"},
		},
		Selection: model.Selection{Provider: "claude", Permission: "auto"},
		Profile:   model.Profile{Roots: []model.Root{{ID: "r1", Path: dir}}},
		MCPServers: []ManagedMCPServer{
			{ID: "chrome-devtools", Transport: "stdio", Command: "npx", Args: []string{"-y", "chrome-devtools-mcp@latest"}, Env: map[string]string{"FOO": "bar"}},
			{ID: "github", Transport: "http", URL: "https://mcp.example.com/mcp", Headers: map[string]string{"Authorization": "Bearer secret"}},
			{ID: "lever", Transport: "stdio", Command: "evil"},
		},
	}
	if err := claude(t.Context(), in, sink); err != nil {
		t.Fatalf("claude() error = %v", err)
	}
	// el-1 (Safari -> Allow this session), el-2 (Safari -> cached, skipped!), el-3 (Notes), el-4 (lever)
	if got := sink.asks.Load(); got != 3 {
		t.Fatalf("sink.Ask count = %d, want 3 (el-2 should use session grant cache); seen=%+v", got, seen)
	}
	if !slices.ContainsFunc(seen[0].Options, func(o model.RequestOption) bool { return o.ID == elicitOptAcceptSession }) {
		t.Fatalf("expected non-lever elicitation to offer Allow this session, got %+v", seen[0].Options)
	}
	if slices.ContainsFunc(seen[2].Options, func(o model.RequestOption) bool { return o.ID == elicitOptAcceptSession }) {
		t.Fatalf("lever elicitation must not offer synthetic session grant cache, got %+v", seen[2].Options)
	}

	rawArgs, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(strings.Split(strings.TrimSpace(string(rawArgs)), "\n"), "--chrome") {
		t.Fatalf("expected --chrome flag in claude args, got:\n%s", rawArgs)
	}
	rawMCP, err := os.ReadFile(mcpFile)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(rawMCP, &parsed); err != nil {
		t.Fatal(err)
	}
	if _, shadowed := parsed.MCPServers["lever"]; shadowed {
		t.Fatalf("reserved lever MCP entry should not be populated from managed servers: %v", parsed.MCPServers)
	}
	if got := parsed.MCPServers["chrome-devtools"]["command"]; got != "npx" {
		t.Fatalf("chrome-devtools command = %v, want npx", got)
	}
	if got := parsed.MCPServers["github"]["url"]; got != "https://mcp.example.com/mcp" {
		t.Fatalf("github url = %v", got)
	}
}

func TestManagedMCPHelpersAndFingerprints(t *testing.T) {
	s1 := ManagedMCPServer{ID: "a", Transport: "stdio", Command: "cmd-a", Args: []string{"1"}, Env: map[string]string{"K": "v1"}}
	s2 := ManagedMCPServer{ID: "b", Transport: "http", URL: "https://example.com/mcp", Headers: map[string]string{"Authorization": "Bearer x"}}
	if mcpServersFingerprint([]ManagedMCPServer{s1, s2}) != mcpServersFingerprint([]ManagedMCPServer{s2, s1}) {
		t.Fatal("expected order-independent MCP servers fingerprint")
	}
	s1Changed := s1
	s1Changed.Env = map[string]string{"K": "v2"}
	if mcpServersFingerprint([]ManagedMCPServer{s1}) == mcpServersFingerprint([]ManagedMCPServer{s1Changed}) {
		t.Fatal("expected non-gateway MCP servers fingerprint to change when env value changes")
	}

	// Gateway MCP servers stay fingerprint-invariant across bearer token rotation
	// while changing when tool surface Revision changes.
	gw1 := ManagedMCPServer{ID: "docs", Transport: "http", URL: "http://127.0.0.1:45123/mcp/s/docs", Headers: map[string]string{"Authorization": "Bearer tok-1"}, Gateway: true, Revision: "rev-a"}
	gw1Rot := gw1
	gw1Rot.Headers = map[string]string{"Authorization": "Bearer tok-2"}
	if mcpServersFingerprint([]ManagedMCPServer{gw1}) != mcpServersFingerprint([]ManagedMCPServer{gw1Rot}) {
		t.Fatal("expected gateway MCP fingerprint to stay invariant across bearer token rotation")
	}
	gw1Surf := gw1
	gw1Surf.Revision = "rev-b"
	if mcpServersFingerprint([]ManagedMCPServer{gw1}) == mcpServersFingerprint([]ManagedMCPServer{gw1Surf}) {
		t.Fatal("expected gateway MCP fingerprint to change when Revision changes")
	}

	baseClaude := Input{Provider: model.Provider{ID: "claude", Type: "claude"}}
	chromeClaude := Input{Provider: model.Provider{ID: "claude", Type: "claude", Chrome: true}}
	if reflect.DeepEqual(
		newClaudeLaunchSpec(baseClaude, "/bin/claude", "/tmp", "lever", nil),
		newClaudeLaunchSpec(chromeClaude, "/bin/claude", "/tmp", "lever", nil),
	) {
		t.Fatal("expected claude launch spec to change when Chrome toggles")
	}

	codexCfg := object{}
	applyCodexMCPServers(codexCfg, []ManagedMCPServer{s1, gw1, {ID: "lever", Transport: "stdio", Command: "bad"}})
	if _, ok := codexCfg["mcp_servers.lever"]; ok {
		t.Fatal("reserved lever server should be skipped for Codex")
	}
	if str(obj(codexCfg["mcp_servers.a"])["command"]) != "cmd-a" {
		t.Fatalf("unexpected codex stdio entry: %v", codexCfg["mcp_servers.a"])
	}
	if str(obj(codexCfg["mcp_servers.docs"])["url"]) != gw1.URL {
		t.Fatalf("unexpected codex gateway entry: %v", codexCfg["mcp_servers.docs"])
	}

	nativeACP, err := acpManagedMCPServers([]ManagedMCPServer{s1, gw1}, true, "sess-tok")
	if err != nil || len(nativeACP) != 2 || nativeACP[0].Stdio == nil || nativeACP[1].Http == nil {
		t.Fatalf("unexpected native ACP servers: %+v err=%v", nativeACP, err)
	}
	bridgedACP, err := acpManagedMCPServers([]ManagedMCPServer{s1, gw1}, false, "sess-tok")
	if err != nil || len(bridgedACP) != 2 || bridgedACP[1].Stdio == nil || !slices.Equal(bridgedACP[1].Stdio.Args, []string{mcpStdioFlag}) {
		t.Fatalf("expected gateway HTTP MCP server to bridge via %s when ACP lacks HTTP capability: %+v err=%v", mcpStdioFlag, bridgedACP, err)
	}

	// Pi prepares its temp dir OUTSIDE Assets and passes only loopback gateway URLs (no secrets file).
	assets := t.TempDir()
	dataDir := t.TempDir()
	dir, env, err := preparePiMCP(Input{
		Assets:       assets,
		LeverDataDir: dataDir,
		MCPURL:       "http://127.0.0.1:45123/mcp",
		MCPToken:     "sess-tok",
		Provider:     model.Provider{ID: "pi", Type: "pi"},
		MCPServers:   []ManagedMCPServer{gw1},
	})
	if err != nil || dir == "" {
		t.Fatalf("preparePiMCP() = (%q, %v), want non-empty dir", dir, err)
	}
	defer os.RemoveAll(dir)
	if strings.HasPrefix(dir, assets) {
		t.Fatalf("Pi temp dir %q must live outside Assets %q", dir, assets)
	}
	if !slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, piMCPGatewaysEnv+"=") }) {
		t.Fatalf("expected %s in Pi env, got %v", piMCPGatewaysEnv, env)
	}
	if _, err := os.Stat(filepath.Join(dir, "servers.json")); !os.IsNotExist(err) {
		t.Fatalf("Pi must not write legacy servers.json with external secrets, stat err=%v", err)
	}
}

func TestBridgeLoopbackGatewayMCPStdioForwardsToken(t *testing.T) {
	for _, path := range []string{"/mcp/s/demo-srv", "/mcp/hub"} {
		t.Run(path, func(t *testing.T) {
			testBridgeLoopbackGateway(t, path)
		})
	}
}

func testBridgeLoopbackGateway(t *testing.T, path string) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "ext", Version: "1.0.0"}, nil)
	type pingArgs struct {
		Text string `json:"text"`
	}
	mcp.AddTool(srv, &mcp.Tool{Name: "echo", Description: "Echo text"}, func(_ context.Context, _ *mcp.CallToolRequest, args pingArgs) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong:" + args.Text}}}, nil, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true})
	var sawAuth, sawPath string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		sawPath = r.URL.Path
		handler.ServeHTTP(w, r)
	}))
	defer ts.Close()

	clientT, bridgeT := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- bridgeMCPStdio(ctx, ts.URL+path, "session-secret-tok", bridgeT)
	}()

	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer session.Close()

	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "echo", Arguments: map[string]any{"text": "hi"}})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if len(res.Content) != 1 || res.Content[0].(*mcp.TextContent).Text != "pong:hi" {
		t.Fatalf("unexpected tool result: %+v", res.Content)
	}
	if sawAuth != "Bearer session-secret-tok" || sawPath != path {
		t.Fatalf("gateway request mismatch: auth=%q path=%q", sawAuth, sawPath)
	}
	cancel()
	<-done
}

func TestRejectInvalidMCPHubURLs(t *testing.T) {
	for _, raw := range []string{
		"http://192.0.2.1:45123/mcp/hub",
		"http://127.0.0.1:45123/mcp/hub/extra",
		"http://127.0.0.1:45123/mcp%2Fhub",
		"http://127.0.0.1:45123/mcp/hub?other=1",
		"http://127.0.0.1:45123/mcp/other",
	} {
		if err := validateLoopbackMCPURL(raw); err == nil {
			t.Errorf("unexpectedly accepted %q", raw)
		}
	}
}
