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
	"os/exec"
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

	mu            sync.Mutex
	configHash    string
	state         string // idle | connecting | ready | needs_auth | backoff
	lastErr       string
	backoffUntil  time.Time
	failTimes     []time.Time
	lastUsed      time.Time
	session       *mcp.ClientSession
	sessionCancel context.CancelFunc
	cmd           *exec.Cmd
	tools         []*mcp.Tool
	instructions  string
	transportUsed string
	activeCalls   map[*execution]int
	callOrder     []*execution
}

// mcpGateway hosts and multiplexes Lever-managed external MCP servers inside
// the Lever Host process so external secrets never leave the Host and stdio
// MCP servers are shared instead of duplicated per provider process.
type mcpGateway struct {
	app    *App
	mu     sync.Mutex
	entries map[mcpGatewayKey]*mcpGatewayEntry
	closed bool
	stopCh chan struct{}
	doneCh chan struct{}
}

func newMCPGateway(a *App) *mcpGateway {
	g := &mcpGateway{
		app:     a,
		entries: map[mcpGatewayKey]*mcpGatewayEntry{},
		stopCh:  make(chan struct{}),
		doneCh:  make(chan struct{}),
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
		var cmd *exec.Cmd
		if idle {
			sess, sessCancel, cmd = e.session, e.sessionCancel, e.cmd
			e.session, e.sessionCancel, e.cmd, e.tools = nil, nil, nil, nil
			e.state = "idle"
		}
		e.mu.Unlock()
		if sessCancel != nil {
			sessCancel()
		}
		if sess != nil {
			closeMCPUpstream(sess, cmd)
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
		e.closeLocked()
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
		e.closeLocked()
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
			key:         key,
			state:       "idle",
			activeCalls: map[*execution]int{},
		}
		g.entries[key] = e
	}
	return e, nil
}

func (e *mcpGatewayEntry) closeLocked() {
	e.mu.Lock()
	sess, sessCancel, cmd := e.session, e.sessionCancel, e.cmd
	e.session, e.sessionCancel, e.cmd, e.tools = nil, nil, nil, nil
	e.state = "idle"
	e.mu.Unlock()
	if sessCancel != nil {
		sessCancel()
	}
	if sess != nil {
		closeMCPUpstream(sess, cmd)
	}
}

func closeMCPUpstream(sess *mcp.ClientSession, cmd *exec.Cmd) {
	if sess != nil {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sess.Close()
		}()
		select {
		case <-done:
		case <-time.After(mcpGatewayCloseWait):
			if cmd != nil {
				device.TerminateCommand(cmd)
			}
		}
	}
	if cmd != nil && cmd.Process != nil && cmd.ProcessState == nil {
		device.TerminateCommand(cmd)
	}
}

func (e *mcpGatewayEntry) pushCaller(owner *execution) {
	if owner == nil {
		return
	}
	e.mu.Lock()
	e.activeCalls[owner]++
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
	if n := e.activeCalls[owner]; n <= 1 {
		delete(e.activeCalls, owner)
		e.callOrder = slices.DeleteFunc(e.callOrder, func(x *execution) bool { return x == owner })
	} else {
		e.activeCalls[owner] = n - 1
	}
	e.lastUsed = time.Now()
	e.mu.Unlock()
}

func (e *mcpGatewayEntry) currentCaller() *execution {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := len(e.callOrder) - 1; i >= 0; i-- {
		if ex := e.callOrder[i]; ex != nil && ex.ctx.Err() == nil {
			return ex
		}
	}
	return nil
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

type mcpAuthRoundTripper struct {
	base            http.RoundTripper
	app             *App
	serverID        string
	headers         map[string]string
	useOAuth        bool
	explicitAuthHdr bool
}

func (t *mcpAuthRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	for k, v := range t.headers {
		out.Header.Set(k, v)
	}
	var usedOAuthToken string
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
	if resp.StatusCode == http.StatusUnauthorized {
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

func buildMCPHTTPClient(app *App, serverID string, headers map[string]string, useOAuth bool, longLived bool) *http.Client {
	transport := &http.Transport{
		DisableKeepAlives: !longLived,
	}
	return &http.Client{
		Transport: &mcpAuthRoundTripper{
			base:            transport,
			app:             app,
			serverID:        serverID,
			headers:         maps.Clone(headers),
			useOAuth:        useOAuth,
			explicitAuthHdr: hasExplicitAuthHeader(headers),
		},
	}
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
) (*mcp.ClientSession, *exec.Cmd, string, error) {
	opts := &mcp.ClientOptions{}
	if elicitHandler != nil {
		opts.ElicitationHandler = elicitHandler
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "lever", Version: "0.6.0"}, opts)

	switch resolved.Transport {
	case "stdio":
		commandPath := resolved.Command
		if p, err := device.Executable(resolved.Command); err == nil {
			commandPath = p
		}
		cmd := device.Command(commandPath, resolved.Args...)
		cmd.Env = mergeProcessEnv(device.Environment(), resolved.Env)
		if cwd != "" {
			cmd.Dir = cwd
		}
		transport := &mcp.CommandTransport{
			Command:           cmd,
			TerminateDuration: mcpGatewayCloseWait,
		}
		sess, err := client.Connect(ctx, transport, nil)
		if err != nil {
			device.TerminateCommand(cmd)
			return nil, nil, "stdio", err
		}
		return sess, cmd, "stdio", nil

	case "sse":
		httpClient := buildMCPHTTPClient(app, srv.ID, resolved.Headers, useOAuth, true)
		transport := &mcp.SSEClientTransport{
			Endpoint:   resolved.URL,
			HTTPClient: httpClient,
		}
		sess, err := client.Connect(ctx, transport, nil)
		if err != nil {
			return nil, nil, "sse", err
		}
		return sess, nil, "sse", nil

	default: // "http" (Streamable HTTP with graceful fallback to legacy SSE on 405/404)
		httpClient := buildMCPHTTPClient(app, srv.ID, resolved.Headers, useOAuth, longLived)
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
			return sess, nil, "http", nil
		}
		// If auth is required, surface immediately without masking via SSE fallback.
		if isMCPAuthRequiredErr(err) {
			return nil, nil, "http", err
		}
		// Fallback to legacy 2024-11-05 SSE when a server rejects Streamable HTTP POST with 404/405.
		errLower := strings.ToLower(err.Error())
		if strings.Contains(errLower, "405") || strings.Contains(errLower, "method not allowed") || strings.Contains(errLower, "404") {
			sseClient := mcp.NewClient(&mcp.Implementation{Name: "lever", Version: "0.6.0"}, opts)
			sseTransport := &mcp.SSEClientTransport{
				Endpoint:   resolved.URL,
				HTTPClient: buildMCPHTTPClient(app, srv.ID, resolved.Headers, useOAuth, true),
			}
			if sseSess, sseErr := sseClient.Connect(ctx, sseTransport, nil); sseErr == nil {
				return sseSess, nil, "sse", nil
			}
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

	entry.mu.Lock()
	if entry.session != nil && entry.configHash == cfgHash {
		entry.lastUsed = time.Now()
		entry.mu.Unlock()
		return entry, nil
	}
	nowTime := time.Now()
	if entry.state == "backoff" && nowTime.Before(entry.backoffUntil) && entry.configHash == cfgHash {
		msg := entry.lastErr
		entry.mu.Unlock()
		if msg == "" {
			msg = fmt.Sprintf("MCP server %q temporarily paused after repeated failures", srv.ID)
		}
		return nil, errors.New(msg)
	}
	oldSess, oldCancel, oldCmd := entry.session, entry.sessionCancel, entry.cmd
	entry.session, entry.sessionCancel, entry.cmd, entry.tools = nil, nil, nil, nil
	entry.state = "connecting"
	entry.configHash = cfgHash
	entry.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	if oldSess != nil {
		closeMCPUpstream(oldSess, oldCmd)
	}

	// Bind long-lived upstream sessions (especially SSE) to App lifetime rather
	// than the per-HTTP-request context, while still enforcing connect timeout
	// and caller cancellation during the initial handshake.
	baseCtx := context.Background()
	if g.app != nil && g.app.ctx != nil {
		baseCtx = g.app.ctx
	}
	sessionCtx, sessionCancel := context.WithCancel(baseCtx)
	timeoutTimer := time.AfterFunc(mcpGatewayConnectTimeout, sessionCancel)
	stopCallerWatch := context.AfterFunc(ctx, sessionCancel)
	handshakeDone := false
	defer func() {
		timeoutTimer.Stop()
		stopCallerWatch()
		if !handshakeDone {
			sessionCancel()
		}
	}()

	sess, cmd, usedTransport, connErr := connectMCPUpstream(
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
		scrubbed := scrubSecrets(connErr.Error(), secretVals)
		g.recordFailure(entry, srv.ID, connErr, scrubbed)
		return nil, errors.New(scrubbed)
	}

	var tools []*mcp.Tool
	for tool, iterErr := range sess.Tools(sessionCtx, nil) {
		if iterErr != nil {
			closeMCPUpstream(sess, cmd)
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
		closeMCPUpstream(sess, cmd)
		return nil, sessionCtx.Err()
	}
	handshakeDone = true

	entry.mu.Lock()
	entry.session = sess
	entry.sessionCancel = sessionCancel
	entry.cmd = cmd
	entry.tools = tools
	entry.instructions = instructions
	entry.transportUsed = usedTransport
	entry.state = "ready"
	entry.lastErr = ""
	entry.failTimes = nil
	entry.backoffUntil = time.Time{}
	entry.lastUsed = time.Now()
	entry.mu.Unlock()

	if g.app != nil {
		_ = g.app.writeMCPToolCache(srv, scopeCWD, instructions, tools)
	}

	// Monitor unexpected upstream exit so the next call reconnects cleanly.
	go func(watched *mcp.ClientSession, cancelFn context.CancelFunc) {
		_ = watched.Wait()
		entry.mu.Lock()
		if entry.session == watched {
			entry.session = nil
			entry.sessionCancel = nil
			entry.cmd = nil
			entry.tools = nil
			if entry.state == "ready" {
				entry.state = "idle"
			}
		}
		entry.mu.Unlock()
		cancelFn()
	}(sess, sessionCancel)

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
	owner := entry.currentCaller()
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

func (g *mcpGateway) callTool(ctx context.Context, srv model.MCPServer, cwd string, owner *execution, name string, args json.RawMessage, isReadOnlyTool bool) (*mcp.CallToolResult, error) {
	var parsedArgs any
	if len(args) > 0 {
		var m map[string]any
		if err := json.Unmarshal(args, &m); err == nil {
			parsedArgs = m
		}
	}
	maxAttempts := 1
	if isReadOnlyTool {
		maxAttempts = 2
	}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		entry, err := g.ensureConnected(ctx, srv, cwd)
		if err != nil {
			return nil, err
		}
		entry.mu.Lock()
		sess := entry.session
		liveTools := slices.Clone(entry.tools)
		entry.mu.Unlock()
		if sess == nil {
			if attempt+1 < maxAttempts {
				continue
			}
			return nil, fmt.Errorf("MCP server %q disconnected", srv.ID)
		}
		if len(liveTools) > 0 && !slices.ContainsFunc(liveTools, func(t *mcp.Tool) bool { return t != nil && t.Name == name }) {
			available := make([]string, 0, min(8, len(liveTools)))
			for _, t := range liveTools {
				if t != nil && t.Name != "" && len(available) < 8 {
					available = append(available, t.Name)
				}
			}
			return nil, fmt.Errorf("MCP tool %q is not available on %q (schema cache refreshed; available tools include: %s)", name, srv.ID, strings.Join(available, ", "))
		}
		entry.pushCaller(owner)
		res, callErr := sess.CallTool(ctx, &mcp.CallToolParams{
			Name:      name,
			Arguments: parsedArgs,
		})
		entry.popCaller(owner)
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
		entry.closeLocked()
		if attempt+1 < maxAttempts {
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
	proxySrv := mcp.NewServer(&mcp.Implementation{Name: srv.ID, Version: "0.6.0"}, opts)
	for _, tool := range tools {
		if !mcpToolAllowed(tool, disabledSet, readOnly) {
			continue
		}
		tCopy := *tool
		if tCopy.InputSchema == nil {
			tCopy.InputSchema = json.RawMessage(`{"type":"object"}`)
		}
		toolName := tCopy.Name
		toolReadOnly := tCopy.Annotations != nil && tCopy.Annotations.ReadOnlyHint
		proxySrv.AddTool(&tCopy, func(callCtx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var rawArgs json.RawMessage
			if req != nil && req.Params != nil {
				rawArgs = req.Params.Arguments
			}
			return g.callTool(callCtx, srv, cwd, owner, toolName, rawArgs, toolReadOnly)
		})
	}
	mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return proxySrv }, &mcp.StreamableHTTPOptions{Stateless: true}).ServeHTTP(w, r)
}
