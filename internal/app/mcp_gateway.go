package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
	"lever/internal/workspace"
)

const (
	mcpGatewayIdleTTL          = 15 * time.Minute
	mcpGatewayReapInterval     = time.Minute
	mcpGatewayConnectTimeout   = 25 * time.Second
	mcpGatewayReconnectWindow  = 30 * time.Second
	mcpGatewayReconnectMaxFail = 5
	mcpGatewayBackoffDuration  = 30 * time.Second
	mcpGatewayCloseWait        = 2 * time.Second
)

type mcpGatewayKey struct {
	serverID string
	cwd      string
}

type mcpGatewayEntry struct {
	key mcpGatewayKey

	connectMu sync.Mutex

	mu               sync.Mutex
	closed           bool
	connectingCancel context.CancelFunc
	configHash       string
	state            string // idle | connecting | ready | needs_auth | backoff
	lastErr          string
	backoffUntil     time.Time
	failTimes        []time.Time
	lastUsed         time.Time
	session          *mcp.ClientSession
	sessionCancel    context.CancelFunc
	proc             *managedMCPProcess
	tools            []*mcp.Tool
	instructions     string
	transportUsed    string
	activeCalls      map[*execution]int
	callSessions     map[*execution]string
	callOrder        []*execution
	hasElicitation   bool
	callWaitCh       chan struct{}
}

// mcpGateway hosts and multiplexes Lever-managed external MCP servers inside
// the Lever Host process so external secrets never leave the Host and stdio
// MCP servers are shared instead of duplicated per provider process.
type mcpGateway struct {
	app           *App
	mu            sync.Mutex
	entries       map[mcpGatewayKey]*mcpGatewayEntry
	elicitServers map[string]bool
	closed        bool
	stopCh        chan struct{}
	doneCh        chan struct{}
}

func newMCPGateway(a *App) *mcpGateway {
	g := &mcpGateway{
		app:           a,
		entries:       map[mcpGatewayKey]*mcpGatewayEntry{},
		elicitServers: map[string]bool{},
		stopCh:        make(chan struct{}),
		doneCh:        make(chan struct{}),
	}
	go g.reapLoop()
	return g
}

func (g *mcpGateway) reapLoop() {
	defer close(g.doneCh)
	tick := time.NewTicker(mcpGatewayReapInterval)
	defer tick.Stop()
	for {
		select {
		case <-g.stopCh:
			return
		case nowTime := <-tick.C:
			g.reapIdle(nowTime)
		}
	}
}

func (g *mcpGateway) reapIdle(nowTime time.Time) {
	g.mu.Lock()
	entries := make([]*mcpGatewayEntry, 0, len(g.entries))
	for _, e := range g.entries {
		entries = append(entries, e)
	}
	g.mu.Unlock()

	for _, e := range entries {
		e.mu.Lock()
		idle := e.session != nil && len(e.activeCalls) == 0 && !e.lastUsed.IsZero() && nowTime.Sub(e.lastUsed) >= mcpGatewayIdleTTL
		var sess *mcp.ClientSession
		var sessCancel context.CancelFunc
		var proc *managedMCPProcess
		if idle {
			sess, sessCancel, proc = e.session, e.sessionCancel, e.proc
			e.session, e.sessionCancel, e.proc, e.tools = nil, nil, nil, nil
			e.state = "idle"
		}
		e.mu.Unlock()
		if sessCancel != nil {
			sessCancel()
		}
		if sess != nil {
			closeMCPUpstream(sess, proc)
		}
	}
}

func (g *mcpGateway) Close() {
	if g == nil {
		return
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return
	}
	g.closed = true
	entries := make([]*mcpGatewayEntry, 0, len(g.entries))
	for k, e := range g.entries {
		entries = append(entries, e)
		delete(g.entries, k)
	}
	close(g.stopCh)
	g.mu.Unlock()
	<-g.doneCh

	for _, e := range entries {
		e.invalidate()
	}
}

// InvalidateServer tears down all cached upstream connections for serverID and
// clears backoff state so the next access reconnects cleanly with fresh config.
func (g *mcpGateway) InvalidateServer(serverID string) {
	if g == nil || serverID == "" {
		return
	}
	g.mu.Lock()
	var victims []*mcpGatewayEntry
	for k, e := range g.entries {
		if k.serverID == serverID {
			victims = append(victims, e)
			delete(g.entries, k)
		}
	}
	g.mu.Unlock()
	for _, e := range victims {
		e.invalidate()
	}
}

// ReconnectServer resets circuit-breaker state for serverID and establishes a fresh connection.
func (g *mcpGateway) ReconnectServer(ctx context.Context, srv model.MCPServer) error {
	if g == nil {
		return nil
	}
	g.InvalidateServer(srv.ID)
	_, err := g.ensureConnected(ctx, srv, "")
	return err
}

func (g *mcpGateway) statusFor(serverID string) (state, lastErr string) {
	if g == nil || serverID == "" {
		return "", ""
	}
	g.mu.Lock()
	var matched []*mcpGatewayEntry
	for k, e := range g.entries {
		if k.serverID == serverID {
			matched = append(matched, e)
		}
	}
	g.mu.Unlock()
	if len(matched) == 0 {
		return "idle", ""
	}
	// Prefer reporting ready > connecting > needs_auth > backoff > idle.
	rank := func(s string) int {
		switch s {
		case "ready":
			return 5
		case "connecting":
			return 4
		case "needs_auth":
			return 3
		case "backoff":
			return 2
		default:
			return 1
		}
	}
	bestState, bestErr := "idle", ""
	for _, e := range matched {
		e.mu.Lock()
		st, errText := e.state, e.lastErr
		e.mu.Unlock()
		if rank(st) > rank(bestState) {
			bestState, bestErr = st, errText
		}
	}
	return bestState, bestErr
}

func (g *mcpGateway) getOrCreateEntry(key mcpGatewayKey) (*mcpGatewayEntry, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil, errors.New("MCP gateway closed")
	}
	e := g.entries[key]
	if e == nil {
		e = &mcpGatewayEntry{
			key:            key,
			state:          "idle",
			activeCalls:    map[*execution]int{},
			callSessions:   map[*execution]string{},
			hasElicitation: g.elicitServers[key.serverID],
		}
		g.entries[key] = e
	}
	return e, nil
}

func (e *mcpGatewayEntry) invalidate() {
	e.mu.Lock()
	e.closed = true
	sess, sessCancel, proc := e.session, e.sessionCancel, e.proc
	connCancel := e.connectingCancel
	waitCh := e.callWaitCh
	e.session, e.sessionCancel, e.proc, e.tools = nil, nil, nil, nil
	e.connectingCancel = nil
	e.callWaitCh = nil
	e.state = "idle"
	e.mu.Unlock()
	if waitCh != nil {
		close(waitCh)
	}
	if connCancel != nil {
		connCancel()
	}
	if sessCancel != nil {
		sessCancel()
	}
	if sess != nil {
		closeMCPUpstream(sess, proc)
	}
}

func (e *mcpGatewayEntry) closeSession(target *mcp.ClientSession) {
	e.mu.Lock()
	if target != nil && e.session != target {
		e.mu.Unlock()
		return
	}
	sess, sessCancel, proc := e.session, e.sessionCancel, e.proc
	e.session, e.sessionCancel, e.proc, e.tools = nil, nil, nil, nil
	if e.state == "ready" {
		e.state = "idle"
	}
	e.mu.Unlock()
	if sessCancel != nil {
		sessCancel()
	}
	if sess != nil {
		closeMCPUpstream(sess, proc)
	}
}

type managedMCPProcess struct {
	managed   *device.ManagedCmd
	in        *os.File
	out       *os.File
	closeIdle func()
	closeOnce sync.Once
}

func (p *managedMCPProcess) stop(grace time.Duration) {
	if p == nil {
		return
	}
	p.closeOnce.Do(func() {
		if p.in != nil {
			_ = p.in.Close()
		}
		if p.managed != nil {
			p.managed.Stop(grace)
		}
		if p.out != nil {
			_ = p.out.Close()
		}
		if p.closeIdle != nil {
			p.closeIdle()
		}
	})
}

func closeMCPUpstream(sess *mcp.ClientSession, proc *managedMCPProcess) {
	if sess != nil {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sess.Close()
		}()
		select {
		case <-done:
		case <-time.After(mcpGatewayCloseWait):
			if proc != nil {
				proc.stop(time.Second)
			}
			<-done
		}
	}
	if proc != nil {
		proc.stop(time.Second)
	}
}

func executionSessionID(owner *execution) string {
	if owner == nil {
		return ""
	}
	owner.mu.Lock()
	sid := owner.session.ID
	owner.mu.Unlock()
	return sid
}

func (e *mcpGatewayEntry) allActiveCallersMatchSessionLocked(sessionID string) bool {
	if len(e.activeCalls) == 0 {
		return true
	}
	if sessionID == "" {
		return false
	}
	for ex := range e.activeCalls {
		if e.callSessions[ex] != sessionID {
			return false
		}
	}
	return true
}

func (e *mcpGatewayEntry) acquireCallSlot(ctx context.Context, owner *execution) (func(), error) {
	if owner == nil {
		return func() {}, nil
	}
	sessionID := executionSessionID(owner)
	for {
		e.mu.Lock()
		if e.closed {
			e.mu.Unlock()
			return nil, errors.New("MCP server connection invalidated")
		}
		if !e.hasElicitation || e.allActiveCallersMatchSessionLocked(sessionID) {
			if e.activeCalls == nil {
				e.activeCalls = map[*execution]int{}
			}
			if e.callSessions == nil {
				e.callSessions = map[*execution]string{}
			}
			e.activeCalls[owner]++
			e.callSessions[owner] = sessionID
			if !slices.Contains(e.callOrder, owner) {
				e.callOrder = append(e.callOrder, owner)
			}
			e.lastUsed = time.Now()
			e.mu.Unlock()
			return func() { e.popCaller(owner) }, nil
		}
		waitCh := e.callWaitCh
		if waitCh == nil {
			waitCh = make(chan struct{})
			e.callWaitCh = waitCh
		}
		e.mu.Unlock()

		select {
		case <-waitCh:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (e *mcpGatewayEntry) pushCaller(owner *execution) {
	if owner == nil {
		return
	}
	sessionID := executionSessionID(owner)
	e.mu.Lock()
	if e.activeCalls == nil {
		e.activeCalls = map[*execution]int{}
	}
	if e.callSessions == nil {
		e.callSessions = map[*execution]string{}
	}
	e.activeCalls[owner]++
	e.callSessions[owner] = sessionID
	if !slices.Contains(e.callOrder, owner) {
		e.callOrder = append(e.callOrder, owner)
	}
	e.lastUsed = time.Now()
	e.mu.Unlock()
}

func (e *mcpGatewayEntry) popCaller(owner *execution) {
	if owner == nil {
		return
	}
	e.mu.Lock()
	ownerFinished := false
	if n := e.activeCalls[owner]; n <= 1 {
		delete(e.activeCalls, owner)
		delete(e.callSessions, owner)
		e.callOrder = slices.DeleteFunc(e.callOrder, func(x *execution) bool { return x == owner })
		ownerFinished = true
	} else {
		e.activeCalls[owner] = n - 1
	}
	if ownerFinished && e.callWaitCh != nil {
		close(e.callWaitCh)
		e.callWaitCh = nil
	}
	e.lastUsed = time.Now()
	e.mu.Unlock()
}

func (e *mcpGatewayEntry) resolveElicitationCaller() (owner *execution, ambiguous bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.hasElicitation = true

	var latest *execution
	var commonSession string
	liveCount := 0
	for _, ex := range e.callOrder {
		if ex == nil || ex.ctx.Err() != nil {
			continue
		}
		sid := e.callSessions[ex]
		if liveCount == 0 {
			commonSession = sid
		} else if commonSession == "" || sid == "" || sid != commonSession {
			return nil, true
		}
		latest = ex
		liveCount++
	}
	return latest, false
}

func mcpResolvedConfigHash(resolved provider.ManagedMCPServer, cwd string) string {
	h := sha256.New()
	raw, _ := json.Marshal(struct {
		Server provider.ManagedMCPServer
		CWD    string
	}{Server: resolved, CWD: cwd})
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))
}

func urlEffectivePort(u *url.URL) string {
	if u == nil {
		return ""
	}
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

func sameParsedURLOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	if a.Scheme == "" || b.Scheme == "" || a.Hostname() == "" || b.Hostname() == "" {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		urlEffectivePort(a) == urlEffectivePort(b)
}

type mcpAuthRoundTripper struct {
	base              http.RoundTripper
	crossOriginBase   http.RoundTripper
	crossOriginPolicy mcpOAuthHTTPPolicy
	app               *App
	serverID          string
	expectedOrigin    *url.URL
	hasExpectedOrigin bool
	headers           map[string]string
	useOAuth          bool
	explicitAuthHdr   bool
}

func stripMCPSecretHeaders(h http.Header, configured map[string]string) {
	if h == nil {
		return
	}
	h.Del("Authorization")
	h.Del("Proxy-Authorization")
	h.Del("Cookie")
	for k := range configured {
		h.Del(k)
	}
}

func validateMCPCrossOriginURL(target, origin *url.URL, policy mcpOAuthHTTPPolicy) error {
	if target == nil || target.Hostname() == "" {
		return errors.New("MCP cross-origin target URL is invalid")
	}
	if origin != nil && strings.EqualFold(origin.Scheme, "https") && !strings.EqualFold(target.Scheme, "https") {
		return fmt.Errorf("MCP cross-origin downgrade from https to %s blocked", target.Scheme)
	}
	return validateMCPOAuthURL(target, policy)
}

func (t *mcpAuthRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	sameOrigin := !t.hasExpectedOrigin || sameParsedURLOrigin(req.URL, t.expectedOrigin)
	out := req.Clone(req.Context())
	if !sameOrigin {
		if err := validateMCPCrossOriginURL(out.URL, t.expectedOrigin, t.crossOriginPolicy); err != nil {
			return nil, err
		}
		stripMCPSecretHeaders(out.Header, t.headers)
		transport := t.crossOriginBase
		if transport == nil {
			transport = t.base
		}
		return transport.RoundTrip(out)
	}
	var usedOAuthToken string
	for k, v := range t.headers {
		out.Header.Set(k, v)
	}
	if t.useOAuth && !t.explicitAuthHdr && t.app != nil && t.serverID != "" {
		tok, err := t.app.ensureValidMCPOAuthToken(req.Context(), t.serverID, false)
		if err != nil {
			return nil, err
		}
		if tok != "" {
			usedOAuthToken = tok
			out.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	resp, err := t.base.RoundTrip(out)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized && sameOrigin {
		www := resp.Header.Values("WWW-Authenticate")
		canReplayBody := req.Body == nil || req.GetBody != nil
		if t.useOAuth && !t.explicitAuthHdr && t.app != nil && t.serverID != "" && usedOAuthToken != "" && canReplayBody {
			// Drain and attempt one single-flight OAuth refresh + retry.
			_ = resp.Body.Close()
			if freshTok, refErr := t.app.ensureValidMCPOAuthToken(req.Context(), t.serverID, true); refErr == nil && freshTok != "" {
				retryReq := req.Clone(req.Context())
				bodyOK := true
				if req.GetBody != nil {
					body, bodyErr := req.GetBody()
					if bodyErr != nil {
						bodyOK = false
					} else {
						retryReq.Body = body
					}
				}
				if bodyOK {
					for k, v := range t.headers {
						retryReq.Header.Set(k, v)
					}
					retryReq.Header.Set("Authorization", "Bearer "+freshTok)
					retryResp, retryErr := t.base.RoundTrip(retryReq)
					if retryErr != nil {
						return nil, retryErr
					}
					if retryResp.StatusCode != http.StatusUnauthorized {
						return retryResp, nil
					}
					www = retryResp.Header.Values("WWW-Authenticate")
					_ = retryResp.Body.Close()
					return nil, &mcpAuthChallengeError{
						StatusCode:      http.StatusUnauthorized,
						WWWAuthenticate: www,
						Message:         "MCP server rejected OAuth token (HTTP 401); sign in again",
					}
				}
			}
		}
		if len(www) > 0 || t.useOAuth {
			_ = resp.Body.Close()
			return nil, &mcpAuthChallengeError{
				StatusCode:      http.StatusUnauthorized,
				WWWAuthenticate: www,
				Message:         "MCP server requires OAuth sign-in (HTTP 401)",
			}
		}
	}
	return resp, nil
}

func hasExplicitAuthHeader(headers map[string]string) bool {
	for k := range headers {
		if strings.EqualFold(k, "Authorization") {
			return true
		}
	}
	return false
}

func buildMCPHTTPClient(app *App, serverID, expectedServerURL string, headers map[string]string, useOAuth bool, longLived bool) *http.Client {
	client, _ := buildMCPHTTPClientWithContext(context.Background(), app, serverID, expectedServerURL, headers, useOAuth, longLived)
	return client
}

func buildMCPHTTPClientWithContext(ctx context.Context, app *App, serverID, expectedServerURL string, headers map[string]string, useOAuth bool, longLived bool) (*http.Client, func()) {
	if ctx == nil {
		ctx = context.Background()
	}
	var expectedURL *url.URL
	trimmed := strings.TrimSpace(expectedServerURL)
	hasExpected := trimmed != ""
	if hasExpected {
		if parsed, err := url.Parse(trimmed); err == nil && parsed.Scheme != "" && parsed.Hostname() != "" {
			expectedURL = parsed
		}
	}
	crossOriginPolicy := deriveMCPOAuthHTTPPolicy(ctx, trimmed)
	clonedHeaders := maps.Clone(headers)
	baseTransport := http.DefaultTransport.(*http.Transport)
	transport := baseTransport.Clone()
	// Keep MCP connections direct. The cross-origin dialer must validate the
	// destination address itself, not an environment proxy's address.
	transport.Proxy = nil
	transport.DisableKeepAlives = !longLived
	crossOriginTransport := transport.Clone()
	crossOriginTransport.DialContext = mcpOAuthDialContext(crossOriginPolicy)
	closeIdle := func() {
		transport.CloseIdleConnections()
		crossOriginTransport.CloseIdleConnections()
	}
	return &http.Client{
		Transport: &mcpAuthRoundTripper{
			base:              transport,
			crossOriginBase:   crossOriginTransport,
			crossOriginPolicy: crossOriginPolicy,
			app:               app,
			serverID:          serverID,
			expectedOrigin:    expectedURL,
			hasExpectedOrigin: hasExpected,
			headers:           clonedHeaders,
			useOAuth:          useOAuth,
			explicitAuthHdr:   hasExplicitAuthHeader(clonedHeaders),
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			origin := expectedURL
			if !hasExpected && len(via) > 0 {
				origin = via[0].URL
			}
			if !sameParsedURLOrigin(req.URL, origin) {
				if err := validateMCPCrossOriginURL(req.URL, origin, crossOriginPolicy); err != nil {
					return err
				}
				stripMCPSecretHeaders(req.Header, clonedHeaders)
			}
			return nil
		},
	}, closeIdle
}

func connectMCPUpstream(
	ctx context.Context,
	app *App,
	srv model.MCPServer,
	resolved provider.ManagedMCPServer,
	useOAuth bool,
	cwd string,
	elicitHandler func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error),
	longLived bool,
) (*mcp.ClientSession, *managedMCPProcess, string, error) {
	opts := &mcp.ClientOptions{}
	if elicitHandler != nil {
		opts.ElicitationHandler = elicitHandler
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "lever", Version: "0.7.0"}, opts)

	switch resolved.Transport {
	case "stdio":
		commandPath := resolved.Command
		if p, err := device.Executable(resolved.Command); err == nil {
			commandPath = p
		}
		inRead, inWrite, err := os.Pipe()
		if err != nil {
			return nil, nil, "stdio", err
		}
		outRead, outWrite, err := os.Pipe()
		if err != nil {
			_ = inRead.Close()
			_ = inWrite.Close()
			return nil, nil, "stdio", err
		}
		cmd := device.Command(commandPath, resolved.Args...)
		cmd.Env = mergeProcessEnv(device.StripControlPlaneEnv(device.Environment()), resolved.Env)
		if cwd != "" {
			cmd.Dir = cwd
		}
		cmd.Stdin = inRead
		cmd.Stdout = outWrite
		managed, err := device.StartManaged(cmd, device.ManagedOptions{
			TrackInLedger: longLived,
			LedgerKind:    "mcp",
		})
		_ = inRead.Close()
		_ = outWrite.Close()
		if err != nil {
			_ = inWrite.Close()
			_ = outRead.Close()
			return nil, nil, "stdio", err
		}
		proc := &managedMCPProcess{managed: managed, in: inWrite, out: outRead}
		transport := &mcp.IOTransport{
			Reader: outRead,
			Writer: inWrite,
		}
		sess, err := client.Connect(ctx, transport, nil)
		if err != nil {
			proc.stop(time.Second)
			return nil, nil, "stdio", err
		}
		return sess, proc, "stdio", nil

	case "sse":
		httpClient, closeIdle := buildMCPHTTPClientWithContext(ctx, app, srv.ID, resolved.URL, resolved.Headers, useOAuth, true)
		transport := &mcp.SSEClientTransport{
			Endpoint:   resolved.URL,
			HTTPClient: httpClient,
		}
		sess, err := client.Connect(ctx, transport, nil)
		if err != nil {
			closeIdle()
			return nil, nil, "sse", err
		}
		return sess, &managedMCPProcess{closeIdle: closeIdle}, "sse", nil

	default: // "http" (Streamable HTTP with graceful fallback to legacy SSE on 405/404)
		httpClient, closeIdle := buildMCPHTTPClientWithContext(ctx, app, srv.ID, resolved.URL, resolved.Headers, useOAuth, longLived)
		maxRetries := -1
		if longLived {
			maxRetries = 2
		}
		streamTransport := &mcp.StreamableClientTransport{
			Endpoint:             resolved.URL,
			HTTPClient:           httpClient,
			DisableStandaloneSSE: true,
			MaxRetries:           maxRetries,
		}
		sess, err := client.Connect(ctx, streamTransport, nil)
		if err == nil {
			return sess, &managedMCPProcess{closeIdle: closeIdle}, "http", nil
		}
		closeIdle()
		// If auth is required, surface immediately without masking via SSE fallback.
		if isMCPAuthRequiredErr(err) {
			return nil, nil, "http", err
		}
		// Fallback to legacy 2024-11-05 SSE when a server rejects Streamable HTTP POST with 404/405.
		errLower := strings.ToLower(err.Error())
		if strings.Contains(errLower, "405") || strings.Contains(errLower, "method not allowed") || strings.Contains(errLower, "404") {
			sseClient := mcp.NewClient(&mcp.Implementation{Name: "lever", Version: "0.7.0"}, opts)
			sseHTTPClient, closeSSEIdle := buildMCPHTTPClientWithContext(ctx, app, srv.ID, resolved.URL, resolved.Headers, useOAuth, true)
			sseTransport := &mcp.SSEClientTransport{
				Endpoint:   resolved.URL,
				HTTPClient: sseHTTPClient,
			}
			if sseSess, sseErr := sseClient.Connect(ctx, sseTransport, nil); sseErr == nil {
				return sseSess, &managedMCPProcess{closeIdle: closeSSEIdle}, "sse", nil
			}
			closeSSEIdle()
		}
		return nil, nil, "http", err
	}
}

func sortMCPTools(tools []*mcp.Tool) []*mcp.Tool {
	slices.SortFunc(tools, func(a, b *mcp.Tool) int {
		return strings.Compare(a.Name, b.Name)
	})
	return tools
}

func (g *mcpGateway) ensureConnected(ctx context.Context, srv model.MCPServer, cwd string) (*mcpGatewayEntry, error) {
	scopeCWD := ""
	if srv.Isolation == model.MCPIsolationWorkspace {
		scopeCWD = cwd
	}
	entry, err := g.getOrCreateEntry(mcpGatewayKey{serverID: srv.ID, cwd: scopeCWD})
	if err != nil {
		return nil, err
	}

	secrets, err := g.app.readMCPSecrets(srv.ID)
	if err != nil {
		return nil, err
	}
	resolved, secretVals, expandErr := g.app.resolveMCPServerForRuntime(srv, secrets)
	if expandErr != nil {
		return nil, expandErr
	}
	useOAuth := effectiveMCPAuthMode(srv, secrets) == model.MCPAuthModeOAuth || (srv.Transport != "stdio" && !hasExplicitAuthHeader(resolved.Headers))
	cfgHash := mcpResolvedConfigHash(resolved, scopeCWD)

	// Fast path: already connected with matching config.
	entry.mu.Lock()
	if !entry.closed && entry.session != nil && entry.configHash == cfgHash {
		entry.lastUsed = time.Now()
		entry.mu.Unlock()
		return entry, nil
	}
	entry.mu.Unlock()

	// Serialize upstream connection attempts per entry so concurrent callers
	// reuse a single live session instead of spawning duplicate subprocesses.
	entry.connectMu.Lock()
	defer entry.connectMu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Bind long-lived upstream sessions (especially SSE) to App lifetime rather
	// than the per-HTTP-request context, while still enforcing connect timeout
	// and caller cancellation during the initial handshake.
	baseCtx := context.Background()
	if g.app != nil && g.app.ctx != nil {
		baseCtx = g.app.ctx
	}
	sessionCtx, sessionCancel := context.WithCancel(baseCtx)
	handshakeDone := false

	entry.mu.Lock()
	if entry.closed {
		entry.mu.Unlock()
		sessionCancel()
		return nil, errors.New("MCP server connection invalidated")
	}
	if entry.session != nil && entry.configHash == cfgHash {
		entry.lastUsed = time.Now()
		entry.mu.Unlock()
		sessionCancel()
		return entry, nil
	}
	nowTime := time.Now()
	if entry.state == "backoff" && nowTime.Before(entry.backoffUntil) && entry.configHash == cfgHash {
		msg := entry.lastErr
		entry.mu.Unlock()
		sessionCancel()
		if msg == "" {
			msg = fmt.Sprintf("MCP server %q temporarily paused after repeated failures", srv.ID)
		}
		return nil, errors.New(msg)
	}
	oldSess, oldCancel, oldProc := entry.session, entry.sessionCancel, entry.proc
	entry.session, entry.sessionCancel, entry.proc, entry.tools = nil, nil, nil, nil
	entry.state = "connecting"
	entry.configHash = cfgHash
	entry.connectingCancel = sessionCancel
	entry.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	if oldSess != nil {
		closeMCPUpstream(oldSess, oldProc)
	}

	timeoutTimer := time.AfterFunc(mcpGatewayConnectTimeout, sessionCancel)
	stopCallerWatch := context.AfterFunc(ctx, sessionCancel)
	defer func() {
		timeoutTimer.Stop()
		stopCallerWatch()
		entry.mu.Lock()
		entry.connectingCancel = nil
		entry.mu.Unlock()
		if !handshakeDone {
			sessionCancel()
		}
	}()

	sess, proc, usedTransport, connErr := connectMCPUpstream(
		sessionCtx,
		g.app,
		srv,
		resolved,
		useOAuth,
		scopeCWD,
		func(elicitCtx context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			return g.handleUpstreamElicitation(elicitCtx, entry, srv.ID, req)
		},
		true,
	)
	if connErr != nil {
		entry.mu.Lock()
		wasClosed := entry.closed
		entry.mu.Unlock()
		if wasClosed {
			return nil, errors.New("MCP server connection invalidated")
		}
		scrubbed := scrubSecrets(connErr.Error(), secretVals)
		g.recordFailure(entry, srv.ID, connErr, scrubbed)
		return nil, errors.New(scrubbed)
	}

	var tools []*mcp.Tool
	for tool, iterErr := range sess.Tools(sessionCtx, nil) {
		if iterErr != nil {
			closeMCPUpstream(sess, proc)
			entry.mu.Lock()
			wasClosed := entry.closed
			entry.mu.Unlock()
			if wasClosed {
				return nil, errors.New("MCP server connection invalidated")
			}
			scrubbed := scrubSecrets(iterErr.Error(), secretVals)
			g.recordFailure(entry, srv.ID, iterErr, scrubbed)
			return nil, errors.New(scrubbed)
		}
		cp := *tool
		tools = append(tools, &cp)
	}
	sortMCPTools(tools)

	var instructions string
	if initRes := sess.InitializeResult(); initRes != nil {
		instructions = initRes.Instructions
	}

	// Handshake succeeded: detach handshake timeout/caller cancellation so the
	// persistent connection stays alive across subsequent HTTP requests.
	timeoutTimer.Stop()
	stopCallerWatch()
	if sessionCtx.Err() != nil {
		closeMCPUpstream(sess, proc)
		entry.mu.Lock()
		if !entry.closed && entry.state == "connecting" {
			entry.state = "idle"
		}
		entry.mu.Unlock()
		return nil, sessionCtx.Err()
	}

	g.mu.Lock()
	entry.mu.Lock()
	entry.connectingCancel = nil
	gatewayClosed := g.closed
	stale := gatewayClosed || entry.closed || g.entries[entry.key] != entry
	if !stale {
		entry.session = sess
		entry.sessionCancel = sessionCancel
		entry.proc = proc
		entry.tools = tools
		entry.instructions = instructions
		entry.transportUsed = usedTransport
		entry.state = "ready"
		entry.lastErr = ""
		entry.failTimes = nil
		entry.backoffUntil = time.Time{}
		entry.lastUsed = time.Now()
		handshakeDone = true
	}
	entry.mu.Unlock()
	g.mu.Unlock()

	if stale {
		sessionCancel()
		closeMCPUpstream(sess, proc)
		if gatewayClosed {
			return nil, errors.New("MCP gateway closed")
		}
		return nil, errors.New("MCP server connection invalidated")
	}

	if g.app != nil {
		_ = g.app.writeMCPToolCache(srv, scopeCWD, instructions, tools)
	}

	// Monitor unexpected upstream exit so the next call reconnects cleanly.
	go func(watched *mcp.ClientSession, watchedProc *managedMCPProcess, cancelFn context.CancelFunc) {
		_ = watched.Wait()
		entry.mu.Lock()
		if entry.session == watched {
			entry.session = nil
			entry.sessionCancel = nil
			entry.proc = nil
			entry.tools = nil
			if entry.state == "ready" {
				entry.state = "idle"
			}
		}
		entry.mu.Unlock()
		cancelFn()
		if watchedProc != nil {
			watchedProc.stop(time.Second)
		}
	}(sess, proc, sessionCancel)

	return entry, nil
}

func (g *mcpGateway) recordFailure(entry *mcpGatewayEntry, serverID string, rawErr error, scrubbed string) {
	nowTime := time.Now()
	entry.mu.Lock()
	entry.lastErr = scrubbed
	if isMCPAuthRequiredErr(rawErr) {
		entry.state = "needs_auth"
		entry.mu.Unlock()
		_ = g.app.Store.Write(context.Background(), func(tx *sql.Tx) error {
			return store.Event(tx, model.Event{Type: "mcp-servers"})
		})
		return
	}
	cutoff := nowTime.Add(-mcpGatewayReconnectWindow)
	kept := entry.failTimes[:0]
	for _, ts := range entry.failTimes {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	kept = append(kept, nowTime)
	entry.failTimes = kept
	if len(entry.failTimes) >= mcpGatewayReconnectMaxFail {
		entry.state = "backoff"
		entry.backoffUntil = nowTime.Add(mcpGatewayBackoffDuration)
		slog.Warn("MCP gateway circuit breaker tripped", "server", serverID, "failures", len(entry.failTimes))
	} else {
		entry.state = "idle"
	}
	entry.mu.Unlock()
}

func (g *mcpGateway) handleUpstreamElicitation(ctx context.Context, entry *mcpGatewayEntry, serverID string, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
	if serverID != "" {
		g.mu.Lock()
		if g.elicitServers == nil {
			g.elicitServers = map[string]bool{}
		}
		g.elicitServers[serverID] = true
		g.mu.Unlock()
	}
	owner, ambiguous := entry.resolveElicitationCaller()
	if ambiguous {
		slog.Warn("declined ambiguous MCP elicitation with concurrent callers from multiple sessions", "server", serverID)
		return &mcp.ElicitResult{Action: "decline"}, nil
	}
	if owner == nil || req == nil || req.Params == nil {
		return &mcp.ElicitResult{Action: "decline"}, nil
	}
	params := req.Params
	msg := strings.TrimSpace(params.Message)
	if msg == "" {
		msg = fmt.Sprintf("Allow %s to continue?", serverID)
	}
	owner.mu.Lock()
	sessionID := owner.session.ID
	chatID := owner.session.ChatID
	runID := owner.run.ID
	owner.mu.Unlock()

	grantKey := serverID + "\x00" + msg
	if params.Mode != "url" && g.app.hasMCPElicitationGrant(sessionID, grantKey) {
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{}}, nil
	}

	rawSchema := jsonMarshalRaw(params.RequestedSchema)
	var modelReq model.Request
	if params.Mode == "url" && strings.TrimSpace(params.URL) != "" {
		modelReq = model.Request{
			ID:        ID(),
			RunID:     runID,
			ChatID:    chatID,
			SessionID: sessionID,
			Kind:      "approval",
			Title:     serverID,
			Detail:    msg + "\n\n" + params.URL,
			Options: []model.RequestOption{
				{ID: "accept", Name: "Allow", Allow: true},
				{ID: "decline", Name: "Decline", Allow: false},
			},
			AllowOnce: &model.Answer{Allow: true, OptionID: "accept", Answers: map[string][]string{}},
			NoTimeout: true,
			Status:    "pending",
		}
	} else {
		built, parseErr := provider.BuildMCPElicitationRequest(serverID, msg, rawSchema)
		if parseErr != nil {
			modelReq = model.Request{
				ID:        ID(),
				RunID:     runID,
				ChatID:    chatID,
				SessionID: sessionID,
				Kind:      "approval",
				Title:     serverID,
				Detail:    msg,
				Options: []model.RequestOption{
					{ID: "accept", Name: "Allow once", Allow: true},
					{ID: "accept_session", Name: "Allow this session", Allow: true},
					{ID: "decline", Name: "Decline", Allow: false},
				},
				AllowOnce: &model.Answer{Allow: true, OptionID: "accept", Answers: map[string][]string{}},
				NoTimeout: true,
				Status:    "pending",
			}
		} else {
			modelReq = built
			modelReq.ID = ID()
			modelReq.RunID = runID
			modelReq.ChatID = chatID
			modelReq.SessionID = sessionID
			modelReq.NoTimeout = true
			modelReq.Status = "pending"
		}
	}

	ans, err := owner.Ask(ctx, modelReq)
	if err != nil {
		return &mcp.ElicitResult{Action: "cancel"}, nil
	}
	if !ans.Allow || ans.OptionID == "decline" {
		return &mcp.ElicitResult{Action: "decline"}, nil
	}
	if ans.OptionID == "accept_session" {
		g.app.grantMCPElicitationSession(sessionID, grantKey)
	}
	content, err := provider.FormatMCPElicitationAnswer(rawSchema, ans)
	if err != nil {
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{}}, nil
	}
	return &mcp.ElicitResult{Action: "accept", Content: content}, nil
}

func (g *mcpGateway) callTool(ctx context.Context, srv model.MCPServer, cwd string, owner *execution, name string, args json.RawMessage, sessionReadOnly bool) (*mcp.CallToolResult, error) {
	if slices.Contains(srv.DisabledTools, name) {
		return nil, fmt.Errorf("MCP tool %q is disabled on server %q", name, srv.ID)
	}
	var parsedArgs any
	if len(args) > 0 {
		var m map[string]any
		if err := json.Unmarshal(args, &m); err == nil {
			parsedArgs = m
		}
	}
	didCall := false
	for attempt := 0; attempt < 2; attempt++ {
		entry, err := g.ensureConnected(ctx, srv, cwd)
		if err != nil {
			return nil, err
		}
		releaseCaller, slotErr := entry.acquireCallSlot(ctx, owner)
		if slotErr != nil {
			return nil, slotErr
		}
		entry.mu.Lock()
		sess := entry.session
		liveTools := slices.Clone(entry.tools)
		entryClosed := entry.closed
		entry.mu.Unlock()
		if entryClosed || sess == nil {
			releaseCaller()
			if !didCall && attempt == 0 {
				continue
			}
			return nil, fmt.Errorf("MCP server %q disconnected", srv.ID)
		}
		var liveTool *mcp.Tool
		for _, t := range liveTools {
			if t != nil && t.Name == name {
				liveTool = t
				break
			}
		}
		if liveTool == nil {
			releaseCaller()
			available := make([]string, 0, min(8, len(liveTools)))
			for _, t := range liveTools {
				if t != nil && t.Name != "" && !slices.Contains(srv.DisabledTools, t.Name) && len(available) < 8 {
					available = append(available, t.Name)
				}
			}
			return nil, fmt.Errorf("MCP tool %q is not available on %q (schema cache refreshed; available tools include: %s)", name, srv.ID, strings.Join(available, ", "))
		}
		liveReadOnly := liveTool.Annotations != nil && liveTool.Annotations.ReadOnlyHint
		if sessionReadOnly && !liveReadOnly {
			releaseCaller()
			return nil, fmt.Errorf("MCP tool %q on %q is not marked read-only and cannot run in read-only mode", name, srv.ID)
		}
		didCall = true
		res, callErr := sess.CallTool(ctx, &mcp.CallToolParams{
			Name:      name,
			Arguments: parsedArgs,
		})
		releaseCaller()
		if callErr == nil {
			return res, nil
		}
		if ctx.Err() != nil || isMCPAuthRequiredErr(callErr) {
			if isMCPAuthRequiredErr(callErr) {
				g.recordFailure(entry, srv.ID, callErr, callErr.Error())
			}
			return nil, callErr
		}
		// Reset the cached upstream session if the transport broke, so future
		// calls reconnect cleanly. Never auto-retry potentially mutating tools.
		entry.closeSession(sess)
		if liveReadOnly && attempt == 0 {
			continue
		}
		return nil, callErr
	}
	return nil, fmt.Errorf("MCP server %q is unavailable", srv.ID)
}

func mcpToolAllowed(tool *mcp.Tool, disabledSet map[string]bool, readOnly bool) bool {
	if tool == nil || tool.Name == "" {
		return false
	}
	if disabledSet[tool.Name] {
		return false
	}
	if readOnly && (tool.Annotations == nil || !tool.Annotations.ReadOnlyHint) {
		return false
	}
	return true
}

// loadServerTools returns a server's tool definitions without spawning an
// upstream process when either an active session or a valid host-local disk
// schema cache is already available.
func (g *mcpGateway) loadServerTools(ctx context.Context, srv model.MCPServer, cwd string, forceConnect bool) ([]*mcp.Tool, string, error) {
	scopeCWD := mcpCacheScopeCWD(srv, cwd)
	if !forceConnect {
		g.mu.Lock()
		entry := g.entries[mcpGatewayKey{serverID: srv.ID, cwd: scopeCWD}]
		g.mu.Unlock()
		if entry != nil {
			entry.mu.Lock()
			hasLive := entry.session != nil && entry.tools != nil
			tools := slices.Clone(entry.tools)
			instructions := entry.instructions
			entry.mu.Unlock()
			if hasLive {
				return tools, instructions, nil
			}
		}
		if g.app != nil {
			if cached, ok := g.app.readMCPToolCache(srv, scopeCWD); ok {
				return slices.Clone(cached.Tools), cached.Instructions, nil
			}
		}
	}
	entry, err := g.ensureConnected(ctx, srv, cwd)
	if err != nil {
		return nil, "", err
	}
	entry.mu.Lock()
	tools := slices.Clone(entry.tools)
	instructions := entry.instructions
	entry.mu.Unlock()
	return tools, instructions, nil
}

func (g *mcpGateway) serveHTTP(w http.ResponseWriter, r *http.Request, owner *execution, serverID string) {
	normID, err := normalizeMCPServerID(serverID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	srv, err := store.Get[model.MCPServer](r.Context(), g.app.Store.ReadDB(), "SELECT data FROM mcp_servers WHERE id=?", normID)
	if err != nil {
		http.Error(w, "MCP server not found", http.StatusNotFound)
		return
	}
	owner.mu.Lock()
	disabledWrites := owner.run.DisableWriteTools
	readOnly := g.app.isReadOnlyExecutionLocked(r.Context(), owner)
	assigned := effectiveMCPServerAgentScope(srv) == model.AgentScopeAll || slices.Contains(owner.profile.MCPServers, normID)
	cwd := workspace.CWD(owner.session.Scope)
	owner.mu.Unlock()

	if disabledWrites || !srv.Enabled || !assigned {
		http.Error(w, "MCP server is not enabled for this Agent", http.StatusForbidden)
		return
	}

	tools, instructions, err := g.loadServerTools(r.Context(), srv, cwd, false)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	disabledSet := make(map[string]bool, len(srv.DisabledTools))
	for _, name := range srv.DisabledTools {
		disabledSet[name] = true
	}

	opts := &mcp.ServerOptions{Instructions: instructions}
	proxySrv := mcp.NewServer(&mcp.Implementation{Name: srv.ID, Version: "0.7.0"}, opts)
	for _, tool := range tools {
		if !mcpToolAllowed(tool, disabledSet, readOnly) {
			continue
		}
		tCopy := *tool
		if tCopy.InputSchema == nil {
			tCopy.InputSchema = json.RawMessage(`{"type":"object"}`)
		}
		toolName := tCopy.Name
		proxySrv.AddTool(&tCopy, func(callCtx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var rawArgs json.RawMessage
			if req != nil && req.Params != nil {
				rawArgs = req.Params.Arguments
			}
			return g.callTool(callCtx, srv, cwd, owner, toolName, rawArgs, readOnly)
		})
	}
	mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return proxySrv }, &mcp.StreamableHTTPOptions{Stateless: true}).ServeHTTP(w, r)
}
