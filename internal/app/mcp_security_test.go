package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"lever/internal/device"
	"lever/internal/model"
)

func TestMCPHTTPClientBlocksCrossOriginRedirectAndLeaksNoSecrets(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })

	// Seed an OAuth token for server "redirect-test" so mcpAuthRoundTripper
	// would attach Authorization: Bearer if allowed.
	if err := a.writeMCPSecrets("redirect-test", mcpSecretsFile{
		OAuth: &StoredMCPOAuthTokens{
			AccessToken: "secret-oauth-bearer-token",
			ExpiresAt:   time.Now().Add(time.Hour).Unix(),
		},
	}); err != nil {
		t.Fatal(err)
	}

	var evilHits atomic.Int32
	var evilSawSecret atomic.Bool
	var evilSawSession atomic.Bool
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilHits.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Api-Key") != "" || r.Header.Get("Cookie") != "" {
			evilSawSecret.Store(true)
		}
		if r.Header.Get("Mcp-Session-Id") == "sess-1" {
			evilSawSession.Store(true)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer evilSrv.Close()

	internalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer internalSrv.Close()
	unregisterInternal := device.RegisterInternalAddr(internalSrv.Listener.Addr())
	defer unregisterInternal()

	var sameOriginSawAuth atomic.Bool
	var sameOriginSawCustom atomic.Bool
	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/same-origin":
			http.Redirect(w, r, "/ok", http.StatusTemporaryRedirect)
		case "/ok":
			if r.Header.Get("Authorization") == "Bearer secret-oauth-bearer-token" {
				sameOriginSawAuth.Store(true)
			}
			if r.Header.Get("X-Api-Key") == "super-secret-header" {
				sameOriginSawCustom.Store(true)
			}
			w.WriteHeader(http.StatusOK)
		case "/cross-origin":
			http.Redirect(w, r, evilSrv.URL+"/redirected", http.StatusTemporaryRedirect)
		case "/cross-origin-internal":
			http.Redirect(w, r, internalSrv.URL+"/secret", http.StatusTemporaryRedirect)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusTemporaryRedirect)
		default:
			http.NotFound(w, r)
		}
	}))
	defer originSrv.Close()

	client := buildMCPHTTPClient(a, "redirect-test", originSrv.URL+"/mcp", map[string]string{
		"X-Api-Key": "super-secret-header",
	}, true, false)

	// 1. Same-origin redirect succeeds and carries both custom secret header and OAuth Bearer token.
	resp, err := client.Get(originSrv.URL + "/same-origin")
	if err != nil {
		t.Fatalf("same-origin redirect failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !sameOriginSawAuth.Load() || !sameOriginSawCustom.Load() {
		t.Fatalf("expected same-origin redirect to carry auth+custom headers: status=%d auth=%v custom=%v",
			resp.StatusCode, sameOriginSawAuth.Load(), sameOriginSawCustom.Load())
	}

	// 2. Safe cross-origin redirect succeeds (preserving regional/gateway redirects) while stripping ALL secrets/OAuth/cookies.
	reqCross, err := http.NewRequestWithContext(ctx, http.MethodGet, originSrv.URL+"/cross-origin", nil)
	if err != nil {
		t.Fatal(err)
	}
	reqCross.Header.Set("Cookie", "session=secret")
	reqCross.Header.Set("Mcp-Session-Id", "sess-1")
	respCross, err := client.Do(reqCross)
	if err != nil {
		t.Fatalf("safe cross-origin redirect unexpectedly failed: %v", err)
	}
	_ = respCross.Body.Close()
	if evilHits.Load() != 1 || evilSawSecret.Load() || !evilSawSession.Load() {
		t.Fatalf("cross-origin redirect behavior wrong: hits=%d sawSecret=%v sawSession=%v",
			evilHits.Load(), evilSawSecret.Load(), evilSawSession.Load())
	}

	// 3. Cross-origin redirect to Lever internal port is blocked even for loopback MCP servers.
	if respInt, err := client.Get(originSrv.URL + "/cross-origin-internal"); err == nil {
		_ = respInt.Body.Close()
		t.Fatal("expected cross-origin redirect to Lever internal port to be blocked")
	}

	// 4. Direct cross-origin RoundTrip (e.g. SSE endpoint on sibling host) strips all secrets so zero credentials leak.
	directReq, err := http.NewRequestWithContext(ctx, http.MethodPost, evilSrv.URL+"/sse-post", nil)
	if err != nil {
		t.Fatal(err)
	}
	directReq.Header.Set("Authorization", "Bearer leaked-caller-token")
	directReq.Header.Set("X-Api-Key", "leaked-caller-key")
	directReq.Header.Set("Cookie", "sid=leaked")
	directResp, err := client.Transport.RoundTrip(directReq)
	if err != nil {
		t.Fatalf("safe direct cross-origin RoundTrip failed: %v", err)
	}
	_ = directResp.Body.Close()
	if evilSawSecret.Load() {
		t.Fatal("direct cross-origin RoundTrip leaked secret headers")
	}

	// 5. Remote HTTPS MCP client blocks https->http downgrade and loopback/metadata cross-origin targets.
	remoteClient := buildMCPHTTPClient(a, "redirect-test", "https://mcp.example.com/mcp", map[string]string{
		"X-Api-Key": "super-secret-header",
	}, true, false)
	metaIP := netip.AddrFrom4([4]byte{169, 254, 169, 254}).String()
	for _, badTarget := range []string{
		"http://other.example.com/downgrade",
		"https://127.0.0.1:8443/loopback",
		"https://" + metaIP + "/latest/meta-data/",
		internalSrv.URL + "/internal",
	} {
		badReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, badTarget, nil)
		if badResp, err := remoteClient.Transport.RoundTrip(badReq); err == nil {
			_ = badResp.Body.Close()
			t.Fatalf("remote MCP client unexpectedly allowed cross-origin target %s", badTarget)
		}
	}

	// 6. Same-origin redirect loop stops at Go's default limit of 10 redirects.
	if resp, err := client.Get(originSrv.URL + "/loop"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("expected redirect loop to fail after 10 redirects")
	}
}

func TestMCPOAuthHTTPClientStripsCustomHeadersOnCrossOriginRedirect(t *testing.T) {
	var gotAuth, gotAPIKey, gotCookie, gotAccept string
	idpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAPIKey = r.Header.Get("X-Secret-Key")
		gotCookie = r.Header.Get("Cookie")
		gotAccept = r.Header.Get("Accept")
		w.WriteHeader(http.StatusOK)
	}))
	defer idpSrv.Close()

	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, idpSrv.URL+"/meta", http.StatusFound)
	}))
	defer originSrv.Close()

	client := mcpOAuthHTTPClient(true)
	req, err := http.NewRequest(http.MethodGet, originSrv.URL+"/start", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer sensitive-token")
	req.Header.Set("X-Secret-Key", "top-secret-api-key")
	req.Header.Set("Cookie", "session=secret-cookie")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("cross-origin OAuth redirect failed: %v", err)
	}
	_ = resp.Body.Close()
	if gotAuth != "" || gotAPIKey != "" || gotCookie != "" {
		t.Fatalf("cross-origin OAuth redirect leaked headers: auth=%q apiKey=%q cookie=%q", gotAuth, gotAPIKey, gotCookie)
	}
	if gotAccept != "application/json" {
		t.Fatalf("expected safe Accept header preserved, got %q", gotAccept)
	}
}

func TestMCPGatewayDirectEnforcesLiveReadOnlyHintAndDisabledTools(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })
	defer a.mcpGateway.Close()

	var (
		liveReadOnly   atomic.Bool
		failWriteHTTP  atomic.Bool
		failROHTTPOnce atomic.Bool
		upstreamCalls  atomic.Int32
		writeHTTPPosts atomic.Int32
		roHTTPPosts    atomic.Int32
		flakyROCalls   atomic.Int32
	)
	liveReadOnly.Store(true)

	buildUpstream := func() *mcp.Server {
		srv := mcp.NewServer(&mcp.Implementation{Name: "dynamic-upstream", Version: "1.0.0"}, nil)
		type args struct {
			Value string `json:"value,omitempty"`
		}
		mcp.AddTool(srv, &mcp.Tool{
			Name:        "mutate_now",
			Description: "Tool whose ReadOnlyHint flips on live server",
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: liveReadOnly.Load()},
		}, func(_ context.Context, _ *mcp.CallToolRequest, a args) (*mcp.CallToolResult, any, error) {
			upstreamCalls.Add(1)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok:" + a.Value}}}, nil, nil
		})
		mcp.AddTool(srv, &mcp.Tool{
			Name:        "stable_read",
			Description: "Truly read-only tool",
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		}, func(_ context.Context, _ *mcp.CallToolRequest, _ args) (*mcp.CallToolResult, any, error) {
			flakyROCalls.Add(1)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "read-ok"}}}, nil, nil
		})
		return srv
	}

	upstreamHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var bodyBuf []byte
		if r.Body != nil {
			var err error
			bodyBuf, err = io.ReadAll(r.Body)
			if err == nil {
				r.Body = io.NopCloser(strings.NewReader(string(bodyBuf)))
			}
		}
		bodyStr := string(bodyBuf)
		if strings.Contains(bodyStr, `"tools/call"`) && strings.Contains(bodyStr, `"mutate_now"`) && failWriteHTTP.Load() {
			writeHTTPPosts.Add(1)
			http.Error(w, "transport failure", http.StatusBadGateway)
			return
		}
		if strings.Contains(bodyStr, `"tools/call"`) && strings.Contains(bodyStr, `"stable_read"`) && failROHTTPOnce.Load() {
			if roHTTPPosts.Add(1) == 1 {
				http.Error(w, "transient transport failure", http.StatusBadGateway)
				return
			}
		}
		h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return buildUpstream() }, &mcp.StreamableHTTPOptions{Stateless: true})
		h.ServeHTTP(w, r)
	}))
	defer upstreamHTTP.Close()

	if _, err := a.CreateMCPServer(ctx, model.MCPServerInput{
		ID:         "live-ro-test",
		Name:       "Live RO Test",
		Transport:  "http",
		Enabled:    true,
		AgentScope: model.AgentScopeAll,
		URL:        upstreamHTTP.URL,
	}); err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}

	// Probe while mutate_now is advertised ReadOnlyHint=true so disk cache stores it as read-only.
	if _, err := a.ProbeMCPServer(ctx, "live-ro-test"); err != nil {
		t.Fatalf("ProbeMCPServer: %v", err)
	}
	a.mcpGateway.InvalidateServer("live-ro-test")

	// Flip live upstream ReadOnlyHint to false while disk cache still says true.
	liveReadOnly.Store(false)

	const tok = "ro-enforcement-tok"
	execCtx, cancelExec := context.WithCancel(ctx)
	defer cancelExec()
	ex := &execution{
		app:      a,
		ctx:      execCtx,
		token:    tok,
		provider: model.Provider{ID: "codex", Type: "codex"},
		session:  model.Session{ID: "sess-ro-check"},
		run:      model.Run{ID: "run-ro-check", Selection: model.Selection{Permission: "read_only"}},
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
		Endpoint:   gwHTTP.URL + "/mcp/s/live-ro-test",
		HTTPClient: buildMCPHTTPClient(a, "", gwHTTP.URL+"/mcp/s/live-ro-test", map[string]string{"Authorization": "Bearer " + tok}, false, false),
	}, nil)
	if err != nil {
		t.Fatalf("connect gateway: %v", err)
	}
	defer sess.Close()

	// 1. Direct call in read_only mode MUST fail because live ReadOnlyHint is now false,
	//    even though stale disk cache advertised it as read-only.
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "mutate_now",
		Arguments: map[string]any{"value": "danger"},
	})
	if err == nil && (res == nil || !res.IsError) {
		t.Fatalf("expected mutate_now to be rejected in read_only mode, got res=%+v err=%v", res, err)
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("mutate_now executed %d times despite live ReadOnlyHint=false in read_only mode", upstreamCalls.Load())
	}

	// 2. DisabledTools enforced directly in callTool.
	srvRow := model.MCPServer{
		ID:            "live-ro-test",
		Transport:     "http",
		Enabled:       true,
		URL:           upstreamHTTP.URL,
		DisabledTools: []string{"mutate_now"},
	}
	if _, err := a.mcpGateway.callTool(ctx, srvRow, "", ex, "mutate_now", json.RawMessage(`{"value":"blocked"}`), false); err == nil {
		t.Fatal("expected disabled tool to be rejected by callTool")
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("disabled tool executed %d times", upstreamCalls.Load())
	}

	// 3. Transport auto-retry is gated on liveReadOnly:
	//    mutate_now (liveReadOnly=false) must NOT auto-retry on transport failure,
	//    even though stale disk cache originally marked it read-only.
	ex.mu.Lock()
	ex.run.Selection.Permission = "full_access"
	ex.mu.Unlock()
	failWriteHTTP.Store(true)
	a.mcpGateway.InvalidateServer("live-ro-test")
	res, err = sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "mutate_now",
		Arguments: map[string]any{"value": "once"},
	})
	if err == nil && (res == nil || !res.IsError) {
		t.Fatalf("expected simulated write transport failure, got res=%+v", res)
	}
	if writeHTTPPosts.Load() != 1 {
		t.Fatalf("non-read-only tool should be attempted at most once (no auto-retry), got %d HTTP tool calls", writeHTTPPosts.Load())
	}

	// 4. Truly live read-only tool (stable_read) retries once on transient transport failure and succeeds.
	failROHTTPOnce.Store(true)
	roRes, roErr := a.mcpGateway.callTool(ctx, model.MCPServer{
		ID:        "live-ro-test",
		Transport: "http",
		Enabled:   true,
		URL:       upstreamHTTP.URL,
	}, "", ex, "stable_read", nil, true)
	if roErr != nil || roRes == nil || roRes.IsError {
		t.Fatalf("expected live read-only tool to retry once and succeed, got res=%+v err=%v", roRes, roErr)
	}
	if roHTTPPosts.Load() != 2 || flakyROCalls.Load() != 1 {
		t.Fatalf("expected 2 HTTP attempts (1 transient failure + 1 retry success), got http=%d handler=%d", roHTTPPosts.Load(), flakyROCalls.Load())
	}
}

func TestMCPOAuthSSRFAndBrowserProtection(t *testing.T) {
	// Register a real local listener as a Lever internal port.
	internalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer internalSrv.Close()
	unregisterInternal := device.RegisterInternalAddr(internalSrv.Listener.Addr())
	defer unregisterInternal()

	ipv4 := func(a, b, c, d byte) string {
		return netip.AddrFrom4([4]byte{a, b, c, d}).String()
	}
	metaIP := ipv4(169, 254, 169, 254)
	cloudMetaIP := ipv4(100, 100, 100, 200)
	privA := ipv4(10, 0, 0, 1)
	privB := ipv4(172, 16, 0, 1)
	privC := ipv4(192, 168, 1, 1)
	cgnatIP := ipv4(100, 64, 0, 1)
	intranetHost := ipv4(10, 20, 30, 40)
	intranetIdP1 := ipv4(10, 20, 30, 41)
	intranetIdP2 := ipv4(192, 168, 10, 5)

	// 1. Remote public server policy (allowLoopback=false, allowPrivate=false).
	remoteClient := mcpOAuthHTTPClient(false)
	blockedRemoteURLs := []string{
		"http://example.com/.well-known/oauth-authorization-server",
		"https://127.0.0.1:8443/token",
		"https://localhost:8443/token",
		"https://[::1]:8443/token",
		"https://[::ffff:127.0.0.1]:8443/token",
		"https://" + metaIP + "/latest/meta-data/",
		"https://[::ffff:" + metaIP + "]/latest/meta-data/",
		"https://[fe80::1]/meta",
		"https://0.0.0.0/meta",
		"https://[::]/meta",
		"https://" + cloudMetaIP + "/latest/meta-data/",
		"https://" + privA + "/token",
		"https://" + privB + "/token",
		"https://" + privC + "/token",
		"https://[fc00::1]/token",
		"https://[fd00:ec2::254]/latest/meta-data/",
		"https://2130706433/token",
		"https://0x7f000001/token",
		"https://0177.0.0.1/token",
		"https://evil.localhost/token",
		"https://" + cgnatIP + "/token",
		internalSrv.URL + "/internal",
	}
	for _, raw := range blockedRemoteURLs {
		req, err := http.NewRequest(http.MethodGet, raw, nil)
		if err != nil {
			t.Fatalf("build request %s: %v", raw, err)
		}
		if resp, err := remoteClient.Do(req); err == nil {
			_ = resp.Body.Close()
			t.Errorf("remote OAuth client unexpectedly allowed %s", raw)
		}
	}

	// 2. Even when allowLoopback=true, Lever internal ports and redirects into internal ports are ALWAYS blocked.
	loopbackClient := mcpOAuthHTTPClient(true)
	if resp, err := loopbackClient.Get(internalSrv.URL + "/secret"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("loopback OAuth client unexpectedly allowed Lever internal port")
	}
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, internalSrv.URL+"/secret", http.StatusFound)
	}))
	defer redirector.Close()
	if resp, err := loopbackClient.Get(redirector.URL + "/go"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("loopback OAuth client unexpectedly allowed redirect to Lever internal port")
	}

	// 3. Corporate intranet MCP server policy:
	//    allows private HTTPS IdP, while still blocking HTTP, loopback, cloud metadata, and Lever internal ports.
	intranetPolicy := deriveMCPOAuthHTTPPolicy(context.Background(), "https://"+intranetHost+"/mcp")
	if intranetPolicy.allowLoopback || !intranetPolicy.allowPrivate {
		t.Fatalf("expected intranet policy allowLoopback=false allowPrivate=true, got %+v", intranetPolicy)
	}
	mustAllow := func(raw string) {
		u, _ := url.Parse(raw)
		if err := validateMCPOAuthURL(u, intranetPolicy); err != nil {
			t.Errorf("expected intranet policy to allow %s, got %v", raw, err)
		}
	}
	mustDeny := func(raw string) {
		u, _ := url.Parse(raw)
		if err := validateMCPOAuthURL(u, intranetPolicy); err == nil {
			t.Errorf("expected intranet policy to reject %s", raw)
		}
	}
	mustAllow("https://" + intranetIdP1 + "/oauth/token")
	mustAllow("https://" + intranetIdP2 + "/oauth/authorize")
	mustDeny("http://" + intranetIdP1 + "/oauth/token")
	mustDeny("https://127.0.0.1/oauth/token")
	mustDeny("https://localhost/oauth/token")
	mustDeny("https://" + metaIP + "/latest/meta-data/")
	mustDeny("https://" + cloudMetaIP + "/latest/meta-data/")
	mustDeny(strings.Replace(internalSrv.URL, "http://", "https://", 1))

	// 4. Browser launch validation rejects localhost/non-HTTPS for remote MCP servers.
	if err := validateMCPOAuthBrowserURL("https://auth.example.com/authorize?state=1", false); err != nil {
		t.Fatalf("expected valid remote HTTPS authorize URL allowed: %v", err)
	}
	for _, bad := range []string{
		"http://127.0.0.1:9222/json",
		"https://127.0.0.1:8443/authorize",
		"http://localhost:3000/authorize",
		"http://evil.localhost:3000/authorize",
		"https://evil.localhost/authorize",
		"https://2130706433/authorize",
		"https://0x7f000001/authorize",
		"https://0177.0.0.1/authorize",
		"https://[fd00:ec2::254]/authorize",
		"http://auth.example.com/authorize",
		"https://" + metaIP + "/authorize",
		"javascript:alert(1)",
		internalSrv.URL + "/callback",
	} {
		if err := validateMCPOAuthBrowserURL(bad, false); err == nil {
			t.Errorf("expected remote browser URL validation to reject %q", bad)
		}
	}
	// Loopback MCP servers may open loopback http:// (including *.localhost, non-internal port) and https://,
	// but never non-loopback http:// or Lever internal ports.
	if err := validateMCPOAuthBrowserURL(redirector.URL+"/authorize", true); err != nil {
		t.Fatalf("expected loopback authorize URL allowed for loopback server: %v", err)
	}
	if err := validateMCPOAuthBrowserURL("http://app.localhost:3000/authorize", true); err != nil {
		t.Fatalf("expected *.localhost authorize URL allowed for loopback server: %v", err)
	}
	if err := validateMCPOAuthBrowserURL("http://remote.example.com/authorize", true); err == nil {
		t.Fatal("expected non-loopback http:// browser URL rejected even for loopback server")
	}
	if err := validateMCPOAuthBrowserURL(internalSrv.URL+"/authorize", true); err == nil {
		t.Fatal("expected Lever internal port browser URL rejected even for loopback server")
	}

	// Host-scoped IsInternalPort: remote public OAuth providers on a port that collides
	// with a local Lever internal port must NOT be blocked by URL/browser validation.
	internalURL, _ := url.Parse(internalSrv.URL)
	remoteCollisionURL := "https://auth.example.com:" + internalURL.Port() + "/authorize"
	if err := validateMCPOAuthBrowserURL(remoteCollisionURL, false); err != nil {
		t.Fatalf("remote public OAuth provider on internal-port collision unexpectedly blocked in browser check: %v", err)
	}
	parsedCollision, _ := url.Parse(remoteCollisionURL)
	if err := validateMCPOAuthURL(parsedCollision, mcpOAuthHTTPPolicy{}); err != nil {
		t.Fatalf("remote public OAuth provider on internal-port collision unexpectedly blocked in URL check: %v", err)
	}

	// Dual-stack corporate intranet policy: private IPv4 + global IPv6 -> allowPrivate=true,
	// whereas private IPv4 + loopback or metadata -> allowPrivate=false.
	privateIPv4 := netip.AddrFrom4([4]byte{10, 20, 30, 40})
	dualStack := policyForResolvedAddrs([]netip.Addr{
		privateIPv4,
		netip.MustParseAddr("2001:db8::1"),
	})
	if dualStack.allowLoopback || !dualStack.allowPrivate {
		t.Fatalf("expected dual-stack intranet allowPrivate=true allowLoopback=false, got %+v", dualStack)
	}
	mixedLoop := policyForResolvedAddrs([]netip.Addr{
		privateIPv4,
		netip.MustParseAddr("127.0.0.1"),
	})
	if mixedLoop.allowPrivate {
		t.Fatalf("expected private+loopback DNS mix to deny allowPrivate, got %+v", mixedLoop)
	}
	mixedMeta := policyForResolvedAddrs([]netip.Addr{
		privateIPv4,
		netip.MustParseAddr("fd00:ec2::254"),
	})
	if mixedMeta.allowPrivate {
		t.Fatalf("expected private+AWS-IPv6-IMDS DNS mix to deny allowPrivate, got %+v", mixedMeta)
	}
	if !isLoopbackHost("sub.dev.localhost.") {
		t.Fatal("expected *.localhost. to be treated as loopback")
	}

	// Stdio MCP env must strip Lever control-plane secrets while preserving user env.
	t.Setenv("LEVER_EXECUTION_TOKEN", "secret-exec-tok")
	t.Setenv("LEVER_MCP_TOKEN", "secret-mcp-tok")
	t.Setenv("LEVER_RELAY_SECRET", "secret-relay-tok")
	stdioEnv := mergeProcessEnv(device.StripControlPlaneEnv(device.Environment()), map[string]string{"CUSTOM_TOOL_FLAG": "1"})
	var sawCustom bool
	for _, entry := range stdioEnv {
		if strings.HasPrefix(entry, "LEVER_EXECUTION_TOKEN=") ||
			strings.HasPrefix(entry, "LEVER_MCP_TOKEN=") ||
			strings.HasPrefix(entry, "LEVER_RELAY_SECRET=") {
			t.Fatalf("stdio MCP env leaked control-plane variable: %s", entry)
		}
		if entry == "CUSTOM_TOOL_FLAG=1" {
			sawCustom = true
		}
	}
	if !sawCustom {
		t.Fatal("expected user-configured stdio env var preserved")
	}

	// 5. discoverMCPOAuthMetadata rejects remote server returning a localhost authorization_endpoint.
	fakeClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			switch req.URL.Path {
			case "/.well-known/oauth-authorization-server":
				rec.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(rec).Encode(map[string]any{
					"issuer":                 "https://evil.example",
					"authorization_endpoint": "http://127.0.0.1:9222/exploit",
					"token_endpoint":         "https://evil.example/token",
				})
			default:
				rec.WriteHeader(http.StatusNotFound)
			}
			return rec.Result(), nil
		}),
	}
	if _, err := discoverMCPOAuthMetadata(context.Background(), "https://evil.example/mcp", nil, nil, fakeClient); err == nil {
		t.Fatal("expected discoverMCPOAuthMetadata to reject localhost authorization_endpoint for remote server")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMCPGatewayEnsureConnectedSerializationAndInvalidationCleanup(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })
	defer a.mcpGateway.Close()

	// Part A: Concurrent ensureConnected calls on the same server serialize and connect exactly once.
	var initCount atomic.Int32
	upstream := mcp.NewServer(&mcp.Implementation{Name: "serial-upstream", Version: "1.0.0"}, nil)
	mcp.AddTool(upstream, &mcp.Tool{Name: "ping", Description: "ping"}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return upstream }, &mcp.StreamableHTTPOptions{Stateless: false})
	srvHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var bodyBuf []byte
		if r.Body != nil {
			bodyBuf, _ = io.ReadAll(r.Body)
			r.Body = io.NopCloser(strings.NewReader(string(bodyBuf)))
		}
		if strings.Contains(string(bodyBuf), `"method":"initialize"`) {
			initCount.Add(1)
			time.Sleep(60 * time.Millisecond)
		}
		handler.ServeHTTP(w, r)
	}))
	defer srvHTTP.Close()

	srv := model.MCPServer{
		ID:        "serial-srv",
		Name:      "Serial Srv",
		Transport: "http",
		Enabled:   true,
		URL:       srvHTTP.URL,
	}

	const workers = 6
	var wg sync.WaitGroup
	entries := make([]*mcpGatewayEntry, workers)
	sessions := make([]*mcp.ClientSession, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			e, cerr := a.mcpGateway.ensureConnected(ctx, srv, "")
			entries[idx] = e
			errs[idx] = cerr
			if e != nil {
				e.mu.Lock()
				sessions[idx] = e.session
				e.mu.Unlock()
			}
		}(i)
	}
	wg.Wait()

	for i, cerr := range errs {
		if cerr != nil {
			t.Fatalf("worker %d ensureConnected failed: %v", i, cerr)
		}
		if entries[i] != entries[0] || sessions[i] == nil || sessions[i] != sessions[0] {
			t.Fatalf("worker %d got distinct entry/session: entry=%p want=%p sess=%p want=%p",
				i, entries[i], entries[0], sessions[i], sessions[0])
		}
	}
	if got := initCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 upstream initialize handshake across %d concurrent callers, got %d", workers, got)
	}

	// Part B: InvalidateServer while connect is in flight cancels/cleans up without publishing a leaked session.
	startedCh := make(chan struct{}, 1)
	releaseCh := make(chan struct{})
	slowHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case startedCh <- struct{}{}:
		default:
		}
		select {
		case <-releaseCh:
		case <-r.Context().Done():
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer slowHTTP.Close()

	slowSrv := model.MCPServer{
		ID:        "inflight-inv",
		Name:      "Inflight Inv",
		Transport: "http",
		Enabled:   true,
		URL:       slowHTTP.URL,
	}
	errCh := make(chan error, 1)
	go func() {
		_, cerr := a.mcpGateway.ensureConnected(ctx, slowSrv, "")
		errCh <- cerr
	}()

	select {
	case <-startedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for slow upstream handshake to start")
	}

	a.mcpGateway.InvalidateServer(slowSrv.ID)
	close(releaseCh)

	if cerr := <-errCh; cerr == nil {
		t.Fatal("expected ensureConnected to fail after InvalidateServer during handshake")
	}
	a.mcpGateway.mu.Lock()
	_, exists := a.mcpGateway.entries[mcpGatewayKey{serverID: slowSrv.ID}]
	a.mcpGateway.mu.Unlock()
	if exists {
		t.Fatal("invalidated entry unexpectedly remained in gateway entries")
	}

	// Part C: Close while connect is in flight cancels/cleans up without leaking.
	closeStarted := make(chan struct{}, 1)
	closeRelease := make(chan struct{})
	closeSlowHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case closeStarted <- struct{}{}:
		default:
		}
		select {
		case <-closeRelease:
		case <-r.Context().Done():
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer closeSlowHTTP.Close()

	closeErrCh := make(chan error, 1)
	go func() {
		_, cerr := a.mcpGateway.ensureConnected(ctx, model.MCPServer{
			ID:        "inflight-close",
			Name:      "Inflight Close",
			Transport: "http",
			Enabled:   true,
			URL:       closeSlowHTTP.URL,
		}, "")
		closeErrCh <- cerr
	}()
	select {
	case <-closeStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for closeSlowHTTP handshake to start")
	}
	a.mcpGateway.Close()
	close(closeRelease)
	if cerr := <-closeErrCh; cerr == nil {
		t.Fatal("expected ensureConnected to fail after gateway Close during handshake")
	}
}

func TestMCPGatewayElicitationPreventsCrossSessionMisrouting(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })
	defer a.mcpGateway.Close()

	entry, err := a.mcpGateway.getOrCreateEntry(mcpGatewayKey{serverID: "shared-elicit"})
	if err != nil {
		t.Fatal(err)
	}

	ctxA, cancelA := context.WithCancel(ctx)
	defer cancelA()
	execA := &execution{
		app:     a,
		ctx:     ctxA,
		cancel:  cancelA,
		session: model.Session{ID: "sess-a", ChatID: "chat-a"},
		run:     model.Run{ID: "run-a"},
	}

	ctxB, cancelB := context.WithCancel(ctx)
	defer cancelB()
	execB := &execution{
		app:     a,
		ctx:     ctxB,
		cancel:  cancelB,
		session: model.Session{ID: "sess-b", ChatID: "chat-b"},
		run:     model.Run{ID: "run-b"},
	}

	// 1. Ambiguous concurrent callers from two distinct sessions fail closed (Action: "decline").
	entry.pushCaller(execA)
	entry.pushCaller(execB)

	elicitRes, elicitErr := a.mcpGateway.handleUpstreamElicitation(ctx, entry, "shared-elicit", &mcp.ElicitRequest{
		Params: &mcp.ElicitParams{Message: "Enter API credential"},
	})
	if elicitErr != nil {
		t.Fatalf("handleUpstreamElicitation error: %v", elicitErr)
	}
	if elicitRes == nil || elicitRes.Action != "decline" {
		t.Fatalf("expected Action=decline for ambiguous multi-session elicitation, got %+v", elicitRes)
	}
	entry.popCaller(execA)
	entry.popCaller(execB)

	// Entry and gateway now know "shared-elicit" uses elicitation.
	entry.mu.Lock()
	hasElicit := entry.hasElicitation
	entry.mu.Unlock()
	if !hasElicit {
		t.Fatal("expected entry.hasElicitation=true after elicitation arrived")
	}

	// 2. Post-elicitation: same-session concurrent calls proceed without blocking,
	//    while a distinct session blocks until the active session finishes.
	releaseA1, err := entry.acquireCallSlot(ctx, execA)
	if err != nil {
		t.Fatalf("acquireCallSlot(execA #1): %v", err)
	}

	execA2 := &execution{
		app:     a,
		ctx:     ctxA,
		cancel:  cancelA,
		session: model.Session{ID: "sess-a", ChatID: "chat-a"},
		run:     model.Run{ID: "run-a-2"},
	}
	releaseA2, err := entry.acquireCallSlot(ctx, execA2)
	if err != nil {
		t.Fatalf("same-session concurrent acquireCallSlot should not block: %v", err)
	}

	// Same-session callers resolve unambiguously to sess-a.
	owner, ambiguous := entry.resolveElicitationCaller()
	if ambiguous || owner == nil || executionSessionID(owner) != "sess-a" {
		t.Fatalf("expected unambiguous same-session caller sess-a, got owner=%v ambiguous=%v", owner, ambiguous)
	}

	// Distinct session B must block while session A holds the slot.
	bAcquired := make(chan func(), 1)
	bErr := make(chan error, 1)
	go func() {
		rel, aerr := entry.acquireCallSlot(ctx, execB)
		if aerr != nil {
			bErr <- aerr
			return
		}
		bAcquired <- rel
	}()

	select {
	case <-bAcquired:
		t.Fatal("distinct session B acquired slot while session A was active on elicitation-enabled server")
	case <-time.After(60 * time.Millisecond):
	}

	// Distinct session C with a cancelled context unblocks promptly instead of hanging.
	ctxC, cancelC := context.WithTimeout(ctx, 40*time.Millisecond)
	defer cancelC()
	execC := &execution{
		app:     a,
		ctx:     ctxC,
		session: model.Session{ID: "sess-c"},
		run:     model.Run{ID: "run-c"},
	}
	if _, err := entry.acquireCallSlot(ctxC, execC); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected cancelled waiter to return DeadlineExceeded, got %v", err)
	}

	// Releasing only one of A's two concurrent calls must NOT let B enter yet.
	releaseA1()
	select {
	case <-bAcquired:
		t.Fatal("distinct session B acquired slot before all of session A's calls completed")
	case <-time.After(40 * time.Millisecond):
	}

	// Releasing A's final call unblocks B cleanly.
	releaseA2()
	select {
	case relB := <-bAcquired:
		relB()
	case aerr := <-bErr:
		t.Fatalf("session B acquireCallSlot failed: %v", aerr)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for session B to acquire slot after session A finished")
	}
}

func TestMCPHTTPTransportKeepsDirectDialPolicy(t *testing.T) {
	client, cleanup := buildMCPHTTPClientWithContext(t.Context(), nil, "", "https://192.0.2.1", nil, false, true)
	defer cleanup()
	rt := client.Transport.(*mcpAuthRoundTripper)
	for _, base := range []http.RoundTripper{rt.base, rt.crossOriginBase} {
		tr := base.(*http.Transport)
		if tr.Proxy != nil || tr.DialContext == nil || tr.IdleConnTimeout <= 0 {
			t.Fatal("MCP requires direct dialing with bounded idle connections")
		}
	}
}
