package workspace

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"lever/internal/device"
)

func TestLoopbackPreviewURLGuard(t *testing.T) {
	allowed := []string{
		"http://localhost:5173",
		"http://127.0.0.1:3000/app",
		"https://[::1]:8443",
		"http://sub.localhost:8080",
		"about:blank",
	}
	for _, u := range allowed {
		if !IsLoopbackPreviewURL(u) {
			t.Errorf("expected allowed loopback URL: %q", u)
		}
	}
	blocked := []string{
		"http://192.0.2.1/latest/meta-data/",
		"https://example.com",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"http://198.51.100.1:8080",
	}
	for _, u := range blocked {
		if IsLoopbackPreviewURL(u) {
			t.Errorf("expected blocked non-loopback URL: %q", u)
		}
	}

	unreg := device.RegisterInternalPort(54321)
	if IsLoopbackPreviewURL("http://127.0.0.1:54321/json/list") {
		t.Errorf("expected registered internal port 54321 to be blocked")
	}
	unreg()
	if !IsLoopbackPreviewURL("http://127.0.0.1:54321/json/list") {
		t.Errorf("expected unregistered port 54321 to be allowed again")
	}
}

func TestRewritePreviewLoopbackTarget(t *testing.T) {
	if got := rewritePreviewLoopbackTarget("http://localhost:5173/app?q=1", device.LoopbackHostIPv6); got != "http://[::1]:5173/app?q=1" {
		t.Fatalf("IPv6 rewrite = %q, want http://[::1]:5173/app?q=1", got)
	}
	if got := rewritePreviewLoopbackTarget("http://localhost:5173/app?q=1", device.LoopbackHostIPv4); got != "http://localhost:5173/app?q=1" {
		t.Fatalf("IPv4 must preserve localhost, got %q", got)
	}
	if got := rewritePreviewLoopbackTarget("http://127.0.0.1:5173/app", device.LoopbackHostIPv6); got != "http://127.0.0.1:5173/app" {
		t.Fatalf("explicit IPv4 literal must not be rewritten, got %q", got)
	}
}

func TestServeRemotePreviewRejectsUnauthorizedPort(t *testing.T) {
	errCh := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			errCh <- err
			return
		}
		defer ws.CloseNow()
		errCh <- ServeRemotePreviewWithOptions(r.Context(), ws, "http://127.0.0.1:2375/version", 800, 600, PreviewOptions{
			AuthorizePort: func(_ context.Context, port int) (string, bool, string) {
				if port == 2375 {
					return "", false, "Port belongs to a sensitive local daemon and is not exposed"
				}
				return device.LoopbackHostIPv4, true, ""
			},
		})
	}))
	defer srv.Close()

	wsURL := "ws" + srv.URL[len("http"):]
	ws, _, err := websocket.Dial(t.Context(), wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()

	_, raw, err := ws.Read(t.Context())
	if err != nil {
		t.Fatalf("expected error frame from rejected preview: %v", err)
	}
	var msg previewServerMsg
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("decode error frame: %v", err)
	}
	if msg.Type != "error" || !strings.Contains(msg.Error, "sensitive local daemon") {
		t.Fatalf("unexpected preview error message: %+v", msg)
	}
	if serveErr := <-errCh; serveErr == nil || errors.Is(serveErr, context.Canceled) {
		t.Fatalf("expected authorization error from ServeRemotePreviewWithOptions, got %v", serveErr)
	}
}

func TestCDPPreviewFetchEnableAndRequestPausedAuthorization(t *testing.T) {
	type cdpCmd struct {
		ID     int64          `json:"id"`
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}

	unregInternal := device.RegisterInternalPort(54999)
	defer unregInternal()

	var (
		cdpMu    sync.Mutex
		commands []cdpCmd
		gotCh    = make(chan cdpCmd, 64)
		cdpPeer  chan *websocket.Conn
	)
	cdpPeer = make(chan *websocket.Conn, 1)

	cdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		cdpPeer <- ws
		for {
			_, raw, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			var cmd cdpCmd
			if json.Unmarshal(raw, &cmd) != nil {
				continue
			}
			cdpMu.Lock()
			commands = append(commands, cmd)
			cdpMu.Unlock()
			gotCh <- cmd
			reply, _ := json.Marshal(map[string]any{"id": cmd.ID, "result": map[string]any{}})
			_ = ws.Write(r.Context(), websocket.MessageText, reply)
		}
	}))
	defer cdpSrv.Close()

	clientMsgs := make(chan previewServerMsg, 16)
	clientSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for {
			_, raw, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			var msg previewServerMsg
			if json.Unmarshal(raw, &msg) == nil {
				clientMsgs <- msg
			}
		}
	}))
	defer clientSrv.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	cdpConn, _, err := websocket.Dial(ctx, "ws"+cdpSrv.URL[len("http"):], nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cdpConn.CloseNow()

	clientConn, _, err := websocket.Dial(ctx, "ws"+clientSrv.URL[len("http"):], nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientConn.CloseNow()

	var authCalls atomic.Int32
	sess := &cdpPreviewSession{
		cdp:     cdpConn,
		client:  clientConn,
		pending: map[int64]chan cdpReply{},
		width:   800,
		height:  600,
		authorizeURL: func(_ context.Context, raw string) (string, error) {
			authCalls.Add(1)
			port, _, isBlank, ok := parseLoopbackPreviewURL(raw)
			if !ok {
				return "", errors.New("non-loopback blocked")
			}
			if isBlank {
				return "about:blank", nil
			}
			if port == 5173 {
				return raw, nil
			}
			return "", errors.New("port blocked by policy")
		},
	}

	go func() { _ = sess.readCDPLoop(ctx) }()

	if err := sess.bootstrap(ctx, "http://127.0.0.1:5173/app", 800, 600); err != nil {
		t.Fatalf("bootstrap failed: %v", err)
	}

	// Verify Fetch.enable was called BEFORE Page.navigate with requestStage=Request.
	cdpMu.Lock()
	fetchIdx, navIdx := -1, -1
	var fetchCmd cdpCmd
	for i, c := range commands {
		if c.Method == "Fetch.enable" && fetchIdx < 0 {
			fetchIdx = i
			fetchCmd = c
		}
		if c.Method == "Page.navigate" && navIdx < 0 {
			navIdx = i
		}
	}
	cdpMu.Unlock()
	if fetchIdx < 0 || navIdx < 0 || fetchIdx >= navIdx {
		t.Fatalf("expected Fetch.enable before Page.navigate (fetchIdx=%d navIdx=%d)", fetchIdx, navIdx)
	}
	patterns, _ := fetchCmd.Params["patterns"].([]any)
	if len(patterns) != 1 {
		t.Fatalf("unexpected Fetch.enable patterns: %#v", fetchCmd.Params)
	}
	pat, _ := patterns[0].(map[string]any)
	if pat["urlPattern"] != "*" || pat["requestStage"] != "Request" {
		t.Fatalf("unexpected Fetch.enable pattern: %#v", pat)
	}

	// Drain initial bootstrap commands and ready message.
	for len(gotCh) > 0 {
		<-gotCh
	}
	select {
	case msg := <-clientMsgs:
		if msg.Type != "ready" {
			t.Fatalf("expected ready message, got %+v", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ready message")
	}

	serverPeer := <-cdpPeer
	sendEvent := func(method string, params map[string]any) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"method": method, "params": params})
		if err := serverPeer.Write(ctx, websocket.MessageText, b); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		reqID        string
		url          string
		resourceType string
		wantMethod   string
	}{
		{"req-allowed-1", "http://127.0.0.1:5173/main.js", "Script", "Fetch.continueRequest"},
		{"req-allowed-2", "http://127.0.0.1:5173/style.css", "Stylesheet", "Fetch.continueRequest"},
		{"req-allowed-ws", "ws://127.0.0.1:5173/hmr", "WebSocket", "Fetch.continueRequest"},
		{"req-allowed-data", "data:image/png;base64,AAAA", "Image", "Fetch.continueRequest"},
		{"req-allowed-blob", "blob:http://127.0.0.1:5173/1234", "Script", "Fetch.continueRequest"},
		{"req-allowed-blank", "about:blank", "Document", "Fetch.continueRequest"},
		{"req-allowed-srcdoc", "about:srcdoc", "Document", "Fetch.continueRequest"},
		{"req-blocked-port", "http://127.0.0.1:2375/version", "Fetch", "Fetch.failRequest"},
		{"req-blocked-doc", "http://127.0.0.1:2375/doc", "Document", "Fetch.failRequest"},
		{"req-blocked-ws", "ws://127.0.0.1:2375/ws", "WebSocket", "Fetch.failRequest"},
		{"req-blocked-internal", "http://127.0.0.1:54999/json/list", "Fetch", "Fetch.failRequest"},
		{"req-blocked-ext", "https://example.com/pixel.png", "Image", "Fetch.failRequest"},
		{"req-blocked-file", "file:///etc/passwd", "Document", "Fetch.failRequest"},
	}

	for _, tc := range cases {
		sendEvent("Fetch.requestPaused", map[string]any{
			"requestId":    tc.reqID,
			"resourceType": tc.resourceType,
			"request":      map[string]any{"url": tc.url},
		})
	}

	decisions := map[string]cdpCmd{}
	for len(decisions) < len(cases) {
		select {
		case cmd := <-gotCh:
			if cmd.Method == "Fetch.continueRequest" || cmd.Method == "Fetch.failRequest" {
				reqID, _ := cmd.Params["requestId"].(string)
				decisions[reqID] = cmd
			}
		case <-time.After(4 * time.Second):
			t.Fatalf("timed out waiting for Fetch responses: got %d/%d", len(decisions), len(cases))
		}
	}

	for _, tc := range cases {
		cmd, ok := decisions[tc.reqID]
		if !ok {
			t.Fatalf("missing response for %s", tc.reqID)
		}
		if cmd.Method != tc.wantMethod {
			t.Errorf("%s (%s): got %s, want %s", tc.reqID, tc.url, cmd.Method, tc.wantMethod)
		}
		if tc.wantMethod == "Fetch.failRequest" && cmd.Params["errorReason"] != "BlockedByClient" {
			t.Errorf("%s: errorReason = %v, want BlockedByClient", tc.reqID, cmd.Params["errorReason"])
		}
	}

	// Benign/error subframes (about:blank, about:srcdoc, chrome-error://chromewebdata/, data:, authorized blob:)
	// must NEVER blank or stop the top frame.
	for _, allowedSub := range []string{
		"about:blank",
		"about:srcdoc",
		"chrome-error://chromewebdata/",
		"data:text/html,<p>inline</p>",
		"blob:http://127.0.0.1:5173/abc-123",
		"blob:null/opaque-id",
	} {
		sendEvent("Page.frameNavigated", map[string]any{
			"frame": map[string]any{
				"id":       "child-ok",
				"parentId": "root-1",
				"url":      allowedSub,
			},
		})
	}
	select {
	case cmd := <-gotCh:
		t.Fatalf("allowed subframe unexpectedly triggered CDP command %+v", cmd)
	case <-time.After(150 * time.Millisecond):
	}

	// Subframe defense-in-depth: unauthorized subframe commit must navigate ONLY
	// that subframe (frameId) to about:blank and NEVER call Page.stopLoading or blank top frame.
	for _, badSub := range []struct {
		id  string
		url string
	}{
		{"child-unauth-http", "http://127.0.0.1:2375/embed"},
		{"child-unauth-blob", "blob:http://127.0.0.1:2375/evil"},
	} {
		sendEvent("Page.frameNavigated", map[string]any{
			"frame": map[string]any{
				"id":       badSub.id,
				"parentId": "root-1",
				"url":      badSub.url,
			},
		})
		select {
		case cmd := <-gotCh:
			if cmd.Method != "Page.navigate" || cmd.Params["url"] != "about:blank" || cmd.Params["frameId"] != badSub.id {
				t.Fatalf("subframe %s (%s): got %+v, want subframe-scoped Page.navigate(frameId=%s, url=about:blank)", badSub.id, badSub.url, cmd, badSub.id)
			}
		case <-time.After(4 * time.Second):
			t.Fatalf("subframe %s fail-safe did not fire", badSub.id)
		}
		select {
		case extra := <-gotCh:
			t.Fatalf("subframe %s unexpectedly triggered extra command %+v", badSub.id, extra)
		case <-time.After(100 * time.Millisecond):
		}
	}

	// Top-level unauthorized navigation DOES stop and blank the top frame.
	sendEvent("Page.frameNavigated", map[string]any{
		"frame": map[string]any{
			"id":       "root-1",
			"parentId": "",
			"url":      "http://127.0.0.1:2375/top",
		},
	})
	sawStop, sawBlankNav := false, false
	deadline := time.After(4 * time.Second)
	for !sawStop || !sawBlankNav {
		select {
		case cmd := <-gotCh:
			if cmd.Method == "Page.stopLoading" {
				sawStop = true
			}
			if cmd.Method == "Page.navigate" && cmd.Params["url"] == "about:blank" && cmd.Params["frameId"] == nil {
				sawBlankNav = true
			}
		case <-deadline:
			t.Fatalf("top-frame fail-safe did not fire (stop=%v blankNav=%v)", sawStop, sawBlankNav)
		}
	}
}

func TestPreviewLoopbackProxyAuthorizesAndBlocksTargets(t *testing.T) {
	// 1. Allowed local dev server supporting both HTTP and WebSocket.
	allowedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer ws.CloseNow()
			typ, data, err := ws.Read(r.Context())
			if err == nil {
				_ = ws.Write(r.Context(), typ, append([]byte("echo:"), data...))
			}
			return
		}
		w.Header().Set("X-Seen-Host", r.Host)
		_, _ = io.WriteString(w, "dev-ok:"+r.URL.Path)
	}))
	defer allowedSrv.Close()
	allowedPort := allowedSrv.Listener.Addr().(*net.TCPAddr).Port

	// 2. Unauthorized local server (e.g. Docker / admin daemon on another loopback port).
	var blockedHits atomic.Int32
	deniedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		blockedHits.Add(1)
		_, _ = io.WriteString(w, "secret")
	}))
	defer deniedSrv.Close()
	deniedPort := deniedSrv.Listener.Addr().(*net.TCPAddr).Port

	// 3. Registered internal port (e.g. Lever API / DevTools).
	internalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		blockedHits.Add(1)
		_, _ = io.WriteString(w, "internal-secret")
	}))
	defer internalSrv.Close()
	internalPort := internalSrv.Listener.Addr().(*net.TCPAddr).Port
	unregInternal := device.RegisterInternalPort(internalPort)
	defer unregInternal()

	proxy, err := startPreviewLoopbackProxy(PreviewOptions{
		BlockedPorts: []int{54888},
		AuthorizePort: func(_ context.Context, port int) (string, bool, string) {
			if port == allowedPort {
				return device.LoopbackHostIPv4, true, ""
			}
			return "", false, "port forbidden by policy"
		},
	})
	if err != nil {
		t.Fatalf("startPreviewLoopbackProxy: %v", err)
	}
	defer proxy.Close()

	// Proxy's own port must be registered as an internal port while active.
	if !device.IsInternalPort(proxy.Port()) {
		t.Fatalf("expected proxy port %d to be registered as internal", proxy.Port())
	}

	proxyURL, _ := url.Parse("http://" + proxy.Addr())
	httpClient := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
		Timeout:   5 * time.Second,
	}

	// Allowed loopback HTTP request succeeds and preserves Host header.
	resp, err := httpClient.Get("http://localhost:" + strconv.Itoa(allowedPort) + "/hello")
	if err != nil {
		t.Fatalf("allowed HTTP via proxy failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "dev-ok:/hello" {
		t.Fatalf("allowed HTTP via proxy: status=%d body=%q", resp.StatusCode, string(body))
	}
	if gotHost := resp.Header.Get("X-Seen-Host"); gotHost != "localhost:"+strconv.Itoa(allowedPort) {
		t.Fatalf("expected preserved Host header, got %q", gotHost)
	}

	// Allowed loopback WebSocket over HTTP proxy Upgrade works end to end.
	wsConn, _, err := websocket.Dial(t.Context(), "ws://localhost:"+strconv.Itoa(allowedPort)+"/ws", &websocket.DialOptions{
		HTTPClient: httpClient,
	})
	if err != nil {
		t.Fatalf("allowed WS via proxy failed: %v", err)
	}
	if err := wsConn.Write(t.Context(), websocket.MessageText, []byte("hmr")); err != nil {
		t.Fatalf("ws write: %v", err)
	}
	_, wsReply, err := wsConn.Read(t.Context())
	wsConn.CloseNow()
	if err != nil || string(wsReply) != "echo:hmr" {
		t.Fatalf("ws reply = %q err=%v, want echo:hmr", string(wsReply), err)
	}

	// Allowed loopback CONNECT tunnel succeeds and relays raw HTTP/WS bytes.
	rawConn, err := net.DialTimeout("tcp", proxy.Addr(), 3*time.Second)
	if err != nil {
		t.Fatalf("dial proxy for CONNECT: %v", err)
	}
	_, _ = io.WriteString(rawConn, "CONNECT localhost:"+strconv.Itoa(allowedPort)+" HTTP/1.1\r\nHost: localhost:"+strconv.Itoa(allowedPort)+"\r\n\r\n")
	br := bufio.NewReader(rawConn)
	connectResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil || connectResp.StatusCode != http.StatusOK {
		rawConn.Close()
		t.Fatalf("allowed CONNECT failed: err=%v resp=%+v", err, connectResp)
	}
	_, _ = io.WriteString(rawConn, "GET /tunnel HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n")
	tunResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		rawConn.Close()
		t.Fatalf("read tunneled HTTP response: %v", err)
	}
	tunBody, _ := io.ReadAll(tunResp.Body)
	tunResp.Body.Close()
	rawConn.Close()
	if tunResp.StatusCode != http.StatusOK || string(tunBody) != "dev-ok:/tunnel" {
		t.Fatalf("tunneled HTTP response: status=%d body=%q", tunResp.StatusCode, string(tunBody))
	}

	// Blocked HTTP requests: unauthorized loopback port, internal port, proxy's own port, and non-loopback hosts.
	blockedHTTP := []string{
		"http://127.0.0.1:" + strconv.Itoa(deniedPort) + "/secret",
		"http://127.0.0.1:" + strconv.Itoa(internalPort) + "/internal",
		"http://127.0.0.1:" + strconv.Itoa(proxy.Port()) + "/loop",
		"http://127.0.0.1:54888/blocked",
		"http://192.0.2.1:80/meta-data",
		"http://example.com:80/",
	}
	for _, target := range blockedHTTP {
		r, err := httpClient.Get(target)
		if err != nil {
			t.Fatalf("GET %s via proxy returned transport error %v, want HTTP 403", target, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("GET %s via proxy returned %d, want 403", target, r.StatusCode)
		}
	}

	// Blocked CONNECT tunnels: unauthorized loopback port, internal port, proxy port, and non-loopback hosts.
	blockedConnect := []string{
		"127.0.0.1:" + strconv.Itoa(deniedPort),
		"127.0.0.1:" + strconv.Itoa(internalPort),
		"127.0.0.1:" + strconv.Itoa(proxy.Port()),
		"example.com:443",
		net.JoinHostPort(net.IPv4(169, 254, 169, 254).String(), "80"),
	}
	for _, target := range blockedConnect {
		c, err := net.DialTimeout("tcp", proxy.Addr(), 3*time.Second)
		if err != nil {
			t.Fatalf("dial proxy for blocked CONNECT %s: %v", target, err)
		}
		_, _ = io.WriteString(c, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n\r\n")
		cr, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: http.MethodConnect})
		c.Close()
		if err != nil {
			t.Fatalf("blocked CONNECT %s read response: %v", target, err)
		}
		if cr.StatusCode != http.StatusForbidden {
			t.Fatalf("blocked CONNECT %s status=%d, want 403", target, cr.StatusCode)
		}
	}

	if hits := blockedHits.Load(); hits != 0 {
		t.Fatalf("blocked/internal servers received %d hits through proxy", hits)
	}

	// Closing proxy unregisters its internal port.
	proxyPort := proxy.Port()
	_ = proxy.Close()
	if device.IsInternalPort(proxyPort) {
		t.Fatalf("expected proxy port %d to be unregistered after Close", proxyPort)
	}
}

func TestCDPPreviewBootstrapFailsClosedWhenFetchEnableFails(t *testing.T) {
	var sawNavigate atomic.Bool
	cdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for {
			_, raw, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			var cmd struct {
				ID     int64  `json:"id"`
				Method string `json:"method"`
			}
			if json.Unmarshal(raw, &cmd) != nil {
				continue
			}
			if cmd.Method == "Page.navigate" {
				sawNavigate.Store(true)
			}
			var reply []byte
			if cmd.Method == "Fetch.enable" {
				reply, _ = json.Marshal(map[string]any{"id": cmd.ID, "error": map[string]any{"message": "Fetch domain unavailable"}})
			} else {
				reply, _ = json.Marshal(map[string]any{"id": cmd.ID, "result": map[string]any{}})
			}
			_ = ws.Write(r.Context(), websocket.MessageText, reply)
		}
	}))
	defer cdpSrv.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cdpConn, _, err := websocket.Dial(ctx, "ws"+cdpSrv.URL[len("http"):], nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cdpConn.CloseNow()

	sess := &cdpPreviewSession{
		cdp:     cdpConn,
		pending: map[int64]chan cdpReply{},
	}
	go func() { _ = sess.readCDPLoop(ctx) }()

	if err := sess.bootstrap(ctx, "http://127.0.0.1:5173/app", 800, 600); err == nil {
		t.Fatal("expected bootstrap to fail when Fetch.enable fails")
	}
	if sawNavigate.Load() {
		t.Fatal("Page.navigate must not execute when Fetch.enable fails")
	}
}
