package app

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"lever/internal/model"
)

func TestMCPEnvExpansionAndSecretScrubbing(t *testing.T) {
	t.Setenv("LEVER_TEST_MCP_TOKEN", "top-secret-env-token-12345")
	t.Setenv("LEVER_TEST_MCP_HOST", "mcp.internal.example")

	expanded, missing, resolved := expandMCPEnvString("Bearer ${LEVER_TEST_MCP_TOKEN}", os.LookupEnv)
	if expanded != "Bearer top-secret-env-token-12345" || len(missing) != 0 || len(resolved) != 1 {
		t.Fatalf("unexpected expansion: expanded=%q missing=%v resolved=%v", expanded, missing, resolved)
	}

	defExpanded, defMissing, _ := expandMCPEnvString("https://${LEVER_TEST_MCP_HOST}/v1/${LEVER_UNSET_VAR:-default-path}", os.LookupEnv)
	if defExpanded != "https://mcp.internal.example/v1/default-path" || len(defMissing) != 0 {
		t.Fatalf("unexpected default expansion: %q missing=%v", defExpanded, defMissing)
	}

	_, miss, _ := expandMCPEnvString("Bearer ${LEVER_DEFINITELY_MISSING_XYZ}", os.LookupEnv)
	if len(miss) != 1 || miss[0] != "LEVER_DEFINITELY_MISSING_XYZ" {
		t.Fatalf("expected missing var reported, got %v", miss)
	}

	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })

	srv := model.MCPServer{
		ID:        "env-test",
		Name:      "Env Test",
		Transport: "http",
		URL:       "https://${LEVER_TEST_MCP_HOST}/mcp",
		Headers:   map[string]string{"Authorization": "Bearer ${LEVER_TEST_MCP_TOKEN}"},
	}
	res, secretVals, err := a.resolveMCPServerForRuntime(srv, mcpSecretsFile{})
	if err != nil {
		t.Fatalf("resolveMCPServerForRuntime: %v", err)
	}
	if res.URL != "https://mcp.internal.example/mcp" || res.Headers["Authorization"] != "Bearer top-secret-env-token-12345" {
		t.Fatalf("unexpected resolved server: %+v", res)
	}
	scrubbed := scrubSecrets("upstream failed with top-secret-env-token-12345", secretVals)
	if strings.Contains(scrubbed, "top-secret-env-token-12345") {
		t.Fatalf("expanded env secret leaked into scrubbed error: %q", scrubbed)
	}
}

func TestMCPGatewaySSEProbeReadOnlyFilterAndIdleTokenBlock(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })

	// Start a legacy SSE MCP server with both a read-only tool and a write tool.
	upstreamSrv := mcp.NewServer(&mcp.Implementation{Name: "sse-upstream", Version: "1.0.0"}, nil)
	type echoArgs struct {
		Text string `json:"text"`
	}
	mcp.AddTool(upstreamSrv, &mcp.Tool{
		Name:        "z_write_item",
		Description: "Mutates state",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false},
	}, func(_ context.Context, _ *mcp.CallToolRequest, args echoArgs) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "wrote:" + args.Text}}}, nil, nil
	})
	mcp.AddTool(upstreamSrv, &mcp.Tool{
		Name:        "a_read_item",
		Description: "Reads state safely",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(_ context.Context, _ *mcp.CallToolRequest, args echoArgs) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "read:" + args.Text}}}, nil, nil
	})

	sseHandler := mcp.NewSSEHandler(func(*http.Request) *mcp.Server { return upstreamSrv }, nil)
	const upstreamHeaderSecret = "Bearer upstream-sse-secret-999"
	sseServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != upstreamHeaderSecret {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		sseHandler.ServeHTTP(w, r)
	}))
	defer sseServer.Close()
	defer a.mcpGateway.Close()

	// Create managed SSE MCP server.
	created, err := a.CreateMCPServer(ctx, model.MCPServerInput{
		ID:            "legacy-sse",
		Name:          "Legacy SSE",
		Transport:     "sse",
		Enabled:       true,
		AgentScope:    model.AgentScopeAll,
		URL:           sseServer.URL,
		SecretHeaders: map[string]string{"Authorization": upstreamHeaderSecret},
	})
	if err != nil {
		t.Fatalf("CreateMCPServer(sse): %v", err)
	}
	if created.Transport != "sse" {
		t.Fatalf("expected transport=sse, got %q", created.Transport)
	}

	// Probe SSE server and verify deterministic alphabetical tool sorting + ReadOnly metadata.
	probed, err := a.ProbeMCPServer(ctx, "legacy-sse")
	if err != nil {
		t.Fatalf("ProbeMCPServer(sse): %v", err)
	}
	if probed.Probe == nil || !probed.Probe.OK || probed.Probe.ToolCount != 2 {
		t.Fatalf("unexpected SSE probe: %+v", probed.Probe)
	}
	if len(probed.Probe.Tools) != 2 || probed.Probe.Tools[0].Name != "a_read_item" || !probed.Probe.Tools[0].ReadOnly || probed.Probe.Tools[1].Name != "z_write_item" || probed.Probe.Tools[1].ReadOnly {
		t.Fatalf("expected sorted tools with readOnly hints, got %+v", probed.Probe.Tools)
	}

	// Mount Lever Host gateway endpoint (/mcp/s/{id}) in an httptest server.
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp/s/{id}", a.MCPServerGateway)
	gwHTTP := httptest.NewServer(mux)
	defer gwHTTP.Close()
	a.URL = gwHTTP.URL

	sessID := "sess-gw-1"
	sessTok := a.sessionMCPToken(sessID)

	// Verify resolveAgentGatewayMCPServers exposes loopback URL with zero upstream secrets.
	gwList, err := a.resolveAgentGatewayMCPServers(ctx, nil, gwHTTP.URL, sessTok)
	if err != nil || len(gwList) != 1 {
		t.Fatalf("resolveAgentGatewayMCPServers: %+v err=%v", gwList, err)
	}
	if !gwList[0].Gateway || gwList[0].URL != gwHTTP.URL+"/mcp/s/legacy-sse" {
		t.Fatalf("unexpected gateway descriptor: %+v", gwList[0])
	}
	if strings.Contains(gwList[0].Headers["Authorization"], upstreamHeaderSecret) {
		t.Fatal("upstream secret must never appear in gateway descriptor")
	}

	// While idle (no active execution), session token must be rejected with 401.
	idleReq, _ := http.NewRequest(http.MethodPost, gwHTTP.URL+"/mcp/s/legacy-sse", strings.NewReader(`{}`))
	idleReq.Header.Set("Authorization", "Bearer "+sessTok)
	idleResp, err := http.DefaultClient.Do(idleReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = idleResp.Body.Close()
	if idleResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 when session is idle, got %d", idleResp.StatusCode)
	}

	// Register an active READ-ONLY execution for sessID.
	execCtx, execCancel := context.WithCancel(ctx)
	defer execCancel()
	ex := &execution{
		app:      a,
		ctx:      execCtx,
		cancel:   execCancel,
		token:    "turn-1-tok",
		provider: model.Provider{ID: "codex", Type: "codex"},
		session:  model.Session{ID: sessID},
		run:      model.Run{ID: "run-ro-1", Selection: model.Selection{Permission: "read_only"}},
	}
	a.mu.Lock()
	a.active[ex.run.ID] = ex
	a.mu.Unlock()

	gwClient := mcp.NewClient(&mcp.Implementation{Name: "provider-sim", Version: "1.0.0"}, nil)
	gwTransport := &mcp.StreamableClientTransport{
		Endpoint: gwHTTP.URL + "/mcp/s/legacy-sse",
		HTTPClient: &http.Client{
			Transport: &mcpAuthRoundTripper{
				base:    &http.Transport{DisableKeepAlives: true},
				headers: map[string]string{"Authorization": "Bearer " + sessTok},
			},
		},
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}
	clientSess, err := gwClient.Connect(ctx, gwTransport, nil)
	if err != nil {
		t.Fatalf("connect gateway: %v", err)
	}
	defer clientSess.Close()

	// In read_only mode, only a_read_item (ReadOnlyHint=true) should be exposed.
	var names []string
	for tool, iterErr := range clientSess.Tools(ctx, nil) {
		if iterErr != nil {
			t.Fatalf("list gateway tools: %v", iterErr)
		}
		names = append(names, tool.Name)
	}
	if len(names) != 1 || names[0] != "a_read_item" {
		t.Fatalf("expected only read-only tool in read_only mode, got %v", names)
	}

	// Calling the read-only tool proxies to the upstream SSE server with upstream secret.
	callRes, err := clientSess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "a_read_item",
		Arguments: map[string]any{"text": "hello"},
	})
	if err != nil {
		t.Fatalf("CallTool via gateway: %v", err)
	}
	if len(callRes.Content) != 1 || callRes.Content[0].(*mcp.TextContent).Text != "read:hello" {
		t.Fatalf("unexpected gateway CallTool result: %+v", callRes.Content)
	}

	// Switch execution to full_access -> both tools exposed and executable.
	ex.mu.Lock()
	ex.run.Selection.Permission = "full_access"
	ex.mu.Unlock()
	names = nil
	for tool, iterErr := range clientSess.Tools(ctx, nil) {
		if iterErr != nil {
			t.Fatalf("list full_access gateway tools: %v", iterErr)
		}
		names = append(names, tool.Name)
	}
	if len(names) != 2 || names[0] != "a_read_item" || names[1] != "z_write_item" {
		t.Fatalf("expected both sorted tools in full_access mode, got %v", names)
	}

	// Remove active execution -> subsequent calls immediately fail (401).
	a.mu.Lock()
	delete(a.active, ex.run.ID)
	a.mu.Unlock()
	if _, err := clientSess.CallTool(ctx, &mcp.CallToolParams{Name: "a_read_item", Arguments: map[string]any{"text": "after"}}); err == nil {
		t.Fatal("expected gateway CallTool to fail after execution ended")
	}
}

func TestMCPOAuth21PKCEDCRAndSingleFlightRefresh(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })

	var (
		mu              sync.Mutex
		registeredCID   = "dcr-client-123"
		expectedVerif   string
		expectedCode    = "auth-code-xyz"
		validToken      = "access-token-v1"
		refreshToken    = "refresh-token-v1"
		refreshCount    atomic.Int32
		rejectRefresh   atomic.Bool
		baseURL         string
	)

	mcpSrv := mcp.NewServer(&mcp.Implementation{Name: "oauth-mcp", Version: "1.0.0"}, nil)
	mcp.AddTool(mcpSrv, &mcp.Tool{Name: "whoami", Description: "Return authenticated user"}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "alice"}}}, nil, nil
	})
	streamHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpSrv }, &mcp.StreamableHTTPOptions{Stateless: true})

	oauthServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource/mcp":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"resource":              baseURL + "/mcp",
				"authorization_servers": []string{baseURL},
				"scopes_supported":      []string{"mcp:read"},
			})
		case "/.well-known/oauth-authorization-server":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                           baseURL,
				"authorization_endpoint":           baseURL + "/authorize",
				"token_endpoint":                   baseURL + "/token",
				"registration_endpoint":            baseURL + "/register",
				"response_types_supported":         []string{"code"},
				"code_challenge_methods_supported": []string{"S256"},
			})
		case "/register":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"client_id": registeredCID,
			})
		case "/token":
			_ = r.ParseForm()
			grant := r.FormValue("grant_type")
			mu.Lock()
			defer mu.Unlock()
			switch grant {
			case "authorization_code":
				if r.FormValue("code") != expectedCode || r.FormValue("client_id") != registeredCID {
					http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
					return
				}
				verifier := r.FormValue("code_verifier")
				sum := sha256.Sum256([]byte(verifier))
				challenge := base64.RawURLEncoding.EncodeToString(sum[:])
				if challenge != expectedVerif {
					http.Error(w, `{"error":"invalid_grant","error_description":"pkce mismatch"}`, http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  validToken,
					"refresh_token": refreshToken,
					"token_type":    "Bearer",
					"expires_in":    3600,
				})
			case "refresh_token":
				refreshCount.Add(1)
				if rejectRefresh.Load() {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
					return
				}
				validToken = "access-token-v2"
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  validToken,
					"refresh_token": "refresh-token-v2",
					"token_type":    "Bearer",
					"expires_in":    3600,
				})
			default:
				http.Error(w, "unsupported grant", http.StatusBadRequest)
			}
		case "/mcp":
			mu.Lock()
			want := "Bearer " + validToken
			mu.Unlock()
			if r.Header.Get("Authorization") != want {
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+baseURL+`/.well-known/oauth-protected-resource/mcp", scope="mcp:read"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			streamHandler.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer oauthServer.Close()
	baseURL = oauthServer.URL

	// Prevent actually opening a real desktop browser in tests.
	a.mcpOAuthOpenBrowser = func(string) error { return nil }

	_, err = a.CreateMCPServer(ctx, model.MCPServerInput{
		ID:        "oauth-demo",
		Name:      "OAuth Demo",
		Transport: "http",
		Enabled:   true,
		URL:       baseURL + "/mcp",
		AuthMode:  model.MCPAuthModeOAuth,
	})
	if err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}

	// 1. Unauthenticated probe reports AuthRequired=true, ErrorCode="oauth_required".
	unauth, err := a.ProbeMCPServer(ctx, "oauth-demo")
	if err != nil {
		t.Fatalf("ProbeMCPServer(unauth): %v", err)
	}
	if unauth.Probe == nil || unauth.Probe.OK || !unauth.Probe.AuthRequired || unauth.Probe.ErrorCode != "oauth_required" {
		t.Fatalf("expected oauth_required probe, got %+v", unauth.Probe)
	}

	// 2. Start OAuth flow: discovers RFC 9728 + RFC 8414, registers client via DCR, returns PKCE authorize URL.
	started, err := a.StartMCPOAuth(ctx, "oauth-demo", true)
	if err != nil {
		t.Fatalf("StartMCPOAuth: %v", err)
	}
	parsedAuth, err := url.Parse(started.AuthorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	if parsedAuth.Query().Get("code_challenge_method") != "S256" || parsedAuth.Query().Get("client_id") != registeredCID {
		t.Fatalf("unexpected authorize URL query: %s", started.AuthorizeURL)
	}
	mu.Lock()
	expectedVerif = parsedAuth.Query().Get("code_challenge")
	mu.Unlock()

	// 3. Simulate browser redirect back to Lever's local callback listener.
	cbURL := started.RedirectURI + "?code=" + url.QueryEscape(expectedCode) + "&state=" + url.QueryEscape(started.State)
	cbResp, err := http.Get(cbURL)
	if err != nil {
		t.Fatalf("GET callback: %v", err)
	}
	_ = cbResp.Body.Close()
	if cbResp.StatusCode != http.StatusOK {
		t.Fatalf("callback status = %d, want 200", cbResp.StatusCode)
	}

	// Verify OAuth tokens are stored in 0600 secret file and NEVER in SQLite.
	var rawRow string
	if err := a.Store.ReadDB().QueryRow("SELECT data FROM mcp_servers WHERE id='oauth-demo'").Scan(&rawRow); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rawRow, "access-token-v1") || strings.Contains(rawRow, "refresh-token-v1") {
		t.Fatalf("OAuth token leaked into SQLite: %s", rawRow)
	}
	secretPath := filepath.Join(a.Store.Dir, "secrets", "mcp.vault")
	vaultBytes, err := os.ReadFile(secretPath)
	if err != nil {
		t.Fatalf("expected encrypted secret vault at %s: %v", secretPath, err)
	}
	if strings.Contains(string(vaultBytes), "access-token-v1") || strings.Contains(string(vaultBytes), "refresh-token-v1") {
		t.Fatalf("plaintext OAuth token leaked into vault file")
	}

	// 4. Authenticated probe succeeds.
	authed, err := a.ProbeMCPServer(ctx, "oauth-demo")
	if err != nil {
		t.Fatalf("ProbeMCPServer(authed): %v", err)
	}
	if authed.AuthStatus != model.MCPAuthStatusAuthenticated || authed.Probe == nil || !authed.Probe.OK || authed.Probe.ToolCount != 1 {
		t.Fatalf("expected authenticated probe OK, got status=%q probe=%+v", authed.AuthStatus, authed.Probe)
	}

	// 5. Simulate server revoking access-token-v1 (401) -> single-flight refresh upgrades to v2 and succeeds!
	mu.Lock()
	validToken = "access-token-v2"
	mu.Unlock()
	refreshedProbe, err := a.ProbeMCPServer(ctx, "oauth-demo")
	if err != nil {
		t.Fatalf("ProbeMCPServer(after 401 refresh): %v", err)
	}
	if refreshedProbe.Probe == nil || !refreshedProbe.Probe.OK || refreshCount.Load() != 1 {
		t.Fatalf("expected single refresh and OK probe, refreshes=%d probe=%+v", refreshCount.Load(), refreshedProbe.Probe)
	}

	// 6. Simulate invalid_grant on forced refresh -> marks NeedsReauth so status becomes needs_auth.
	rejectRefresh.Store(true)
	if _, err := a.ensureValidMCPOAuthToken(ctx, "oauth-demo", true); err == nil {
		t.Fatal("expected error when refresh returns invalid_grant")
	}
	listed, err := a.MCPServers(ctx)
	if err != nil || len(listed) != 1 || listed[0].AuthStatus != model.MCPAuthStatusNeedsAuth {
		t.Fatalf("expected authStatus=needs_auth after invalid_grant, got %+v err=%v", listed, err)
	}

	// 7. Logout clears OAuth tokens completely.
	loggedOut, err := a.LogoutMCPOAuth(ctx, "oauth-demo")
	if err != nil {
		t.Fatalf("LogoutMCPOAuth: %v", err)
	}
	if loggedOut.AuthStatus != model.MCPAuthStatusNeedsAuth {
		t.Fatalf("expected needs_auth after logout, got %q", loggedOut.AuthStatus)
	}
	secrets, err := a.readMCPSecrets("oauth-demo")
	if err != nil || secrets.OAuth != nil {
		t.Fatalf("expected OAuth secrets cleared, got %+v err=%v", secrets.OAuth, err)
	}
}
