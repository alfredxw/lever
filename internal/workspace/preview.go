package workspace

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"lever/internal/device"
)

// Max concurrent headless Chromium preview processes per host.
var previewSem = make(chan struct{}, 4)

// IsLoopbackPreviewURL verifies that a URL targets localhost / 127.0.0.0/8 /
// [::1] (or about:blank) and does not target blocked internal ports, preventing
// SSRF against internal networks or Lever/DevTools control ports.
func IsLoopbackPreviewURL(raw string, blockedPorts ...int) bool {
	port, _, isBlank, ok := parseLoopbackPreviewURL(raw)
	if !ok {
		return false
	}
	if isBlank {
		return true
	}
	if device.IsInternalPort(port) {
		return false
	}
	for _, bp := range blockedPorts {
		if bp > 0 && port == bp {
			return false
		}
	}
	return true
}

func parseLoopbackPreviewURL(raw string) (port int, host string, isBlank bool, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "about:blank" || raw == "about:srcdoc" {
		return 0, "", true, true
	}
	u, err := url.Parse(raw)
	if err != nil {
		return 0, "", false, false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return 0, "", false, false
	}
	host = strings.ToLower(u.Hostname())
	isLocal := host == "localhost" || strings.HasSuffix(host, ".localhost")
	if !isLocal {
		ip := net.ParseIP(host)
		isLocal = ip != nil && ip.IsLoopback()
	}
	if !isLocal {
		return 0, "", false, false
	}
	port, _ = strconv.Atoi(u.Port())
	if port == 0 {
		if scheme == "https" {
			port = 443
		} else {
			port = 80
		}
	}
	return port, host, false, true
}

// rewritePreviewLoopbackTarget rewrites "localhost" to "[::1]" only when the
// target port is confirmed to be listening strictly on IPv6 loopback, so
// IPv6-only dev servers work under Chromium's hermetic host-resolver rules
// without weakening DNS confinement.
func rewritePreviewLoopbackTarget(rawURL, connectHost string) string {
	if connectHost != device.LoopbackHostIPv6 {
		return rawURL
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return rawURL
	}
	if !strings.EqualFold(u.Hostname(), "localhost") {
		return rawURL
	}
	if p := u.Port(); p != "" {
		u.Host = net.JoinHostPort(device.LoopbackHostIPv6, p)
	} else {
		u.Host = "[" + device.LoopbackHostIPv6 + "]"
	}
	return u.String()
}

// PreviewOptions customizes host port authorization for ServeRemotePreviewWithOptions.
type PreviewOptions struct {
	BlockedPorts  []int
	AuthorizePort func(ctx context.Context, port int) (connectHost string, allowed bool, reason string)
}

// FindHeadlessBrowser locates a local Chromium/Chrome/Edge/Brave binary for
// headless remote preview. Respects LEVER_BROWSER_BIN first.
func FindHeadlessBrowser() string {
	if env := strings.TrimSpace(os.Getenv("LEVER_BROWSER_BIN")); env != "" {
		if info, err := os.Stat(env); err == nil && !info.IsDir() {
			return env
		}
	}
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Google Chrome Canary.app/Contents/MacOS/Google Chrome Canary",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
		if home, err := os.UserHomeDir(); err == nil {
			matches, _ := filepath.Glob(filepath.Join(home, "Library/Caches/ms-playwright/chromium-*/chrome-mac*/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing"))
			candidates = append(candidates, matches...)
		}
	case "linux":
		for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "brave-browser", "microsoft-edge"} {
			if p, err := exec.LookPath(name); err == nil {
				return p
			}
		}
		if home, err := os.UserHomeDir(); err == nil {
			matches, _ := filepath.Glob(filepath.Join(home, ".cache/ms-playwright/chromium-*/chrome-linux/chrome"))
			candidates = append(candidates, matches...)
		}
	case "windows":
		for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")} {
			if base == "" {
				continue
			}
			candidates = append(candidates,
				filepath.Join(base, "Google/Chrome/Application/chrome.exe"),
				filepath.Join(base, "Microsoft/Edge/Application/msedge.exe"),
				filepath.Join(base, "Chromium/Application/chrome.exe"),
			)
		}
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

type previewClientMsg struct {
	Type     string  `json:"type"`
	URL      string  `json:"url,omitempty"`
	Width    int     `json:"width,omitempty"`
	Height   int     `json:"height,omitempty"`
	Mobile   bool    `json:"mobile,omitempty"`
	Action   string  `json:"action,omitempty"`
	X        float64 `json:"x,omitempty"`
	Y        float64 `json:"y,omitempty"`
	DeltaX   float64 `json:"deltaX,omitempty"`
	DeltaY   float64 `json:"deltaY,omitempty"`
	Button   string  `json:"button,omitempty"`
	ClickCnt int     `json:"clickCount,omitempty"`
	Key      string  `json:"key,omitempty"`
	Code     string  `json:"code,omitempty"`
	Text     string  `json:"text,omitempty"`
	KeyCode  int     `json:"keyCode,omitempty"`
}

type previewServerMsg struct {
	Type    string          `json:"type"`
	URL     string          `json:"url,omitempty"`
	Title   string          `json:"title,omitempty"`
	Width   int             `json:"width,omitempty"`
	Height  int             `json:"height,omitempty"`
	Error   string          `json:"error,omitempty"`
	DataURL string          `json:"dataUrl,omitempty"`
	Element *PreviewElement `json:"element,omitempty"`
}

type PreviewElement struct {
	URL      string `json:"url"`
	Tag      string `json:"tag"`
	Text     string `json:"text"`
	Selector string `json:"selector"`
}

// ServeRemotePreviewWithOptions is like ServeRemotePreview with an optional
// unified host port authorization gate applied to initial and subsequent
// navigations.
func ServeRemotePreviewWithOptions(ctx context.Context, clientWS *websocket.Conn, initialURL string, width, height int, opts PreviewOptions) error {
	if initialURL == "" {
		initialURL = "about:blank"
	}
	authorizeURL := func(checkCtx context.Context, raw string, extraBlocked ...int) (string, error) {
		blocked := opts.BlockedPorts
		if len(extraBlocked) > 0 {
			blocked = append(append([]int(nil), opts.BlockedPorts...), extraBlocked...)
		}
		if !IsLoopbackPreviewURL(raw, blocked...) {
			return "", errors.New("Remote preview only allows localhost / 127.0.0.1 / [::1] dev server URLs")
		}
		port, _, isBlank, ok := parseLoopbackPreviewURL(raw)
		if !ok {
			return "", errors.New("Remote preview only allows localhost / 127.0.0.1 / [::1] dev server URLs")
		}
		if isBlank {
			return "about:blank", nil
		}
		var connectHost string
		if opts.AuthorizePort != nil {
			host, allowed, reason := opts.AuthorizePort(checkCtx, port)
			if !allowed {
				if reason == "" {
					reason = "Navigation to this loopback port is forbidden"
				}
				return "", errors.New(reason)
			}
			connectHost = host
		} else if host, ok := device.ResolveListeningLoopbackHost(checkCtx, port, ""); ok {
			connectHost = host
		}
		return rewritePreviewLoopbackTarget(raw, connectHost), nil
	}
	resolvedInitialURL, err := authorizeURL(ctx, initialURL)
	if err != nil {
		_ = writePreviewJSON(ctx, clientWS, previewServerMsg{
			Type:  "error",
			Error: err.Error(),
		})
		return err
	}
	initialURL = resolvedInitialURL
	bin := FindHeadlessBrowser()
	if bin == "" {
		_ = writePreviewJSON(ctx, clientWS, previewServerMsg{
			Type:  "error",
			Error: "No Chrome/Chromium binary found on host (set LEVER_BROWSER_BIN or install Chrome)",
		})
		return errors.New("headless browser binary not found")
	}

	select {
	case previewSem <- struct{}{}:
		defer func() { <-previewSem }()
	default:
		_ = writePreviewJSON(ctx, clientWS, previewServerMsg{
			Type:  "error",
			Error: "Too many active remote browser preview sessions (limit 4)",
		})
		return errors.New("preview concurrency limit reached")
	}

	if width < 240 || width > 2560 {
		width = 1280
	}
	if height < 240 || height > 2560 {
		height = 800
	}

	profileDir, err := os.MkdirTemp("", "lever-preview-*")
	if err != nil {
		return err
	}
	_ = os.Chmod(profileDir, 0o700)
	defer os.RemoveAll(profileDir)

	proxy, err := startPreviewLoopbackProxy(opts)
	if err != nil {
		_ = writePreviewJSON(ctx, clientWS, previewServerMsg{
			Type:  "error",
			Error: "Failed to initialize preview proxy: " + err.Error(),
		})
		return err
	}
	defer proxy.Close()

	// Socket-level loopback confinement: route ALL browser traffic (including
	// loopback HTTP, HTTPS CONNECT, WebSockets, Service Workers, Shared Workers,
	// and popups via <-loopback) through our per-session authorizing loopback
	// proxy, fail all external DNS, and disable WebRTC UDP leaks.
	args := []string{
		"--headless=new",
		"--remote-debugging-port=0",
		"--remote-debugging-address=127.0.0.1",
		"--user-data-dir=" + profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-sync",
		"--disable-translate",
		"--metrics-recording-only",
		"--mute-audio",
		"--hide-scrollbars",
		"--host-resolver-rules=MAP localhost 127.0.0.1, MAP *.localhost 127.0.0.1, MAP * ~NOTFOUND",
		"--proxy-server=http://" + proxy.Addr(),
		"--proxy-bypass-list=<-loopback>",
		"--webrtc-ip-handling-policy=disable_non_proxied_udp",
		fmt.Sprintf("--window-size=%d,%d", width, height),
		"about:blank",
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		args = append(args, "--no-sandbox")
	}

	procCtx, procCancel := context.WithCancel(ctx)
	defer procCancel()

	// StartManaged configures OS process-tree isolation before launch so
	// helper/renderer children are terminated cleanly with the parent browser.
	errRead, errWrite, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd := device.Command(bin, args...)
	cmd.Stderr = errWrite
	managed, err := device.StartManaged(cmd)
	_ = errWrite.Close()
	if err != nil {
		_ = errRead.Close()
		return err
	}
	defer func() {
		procCancel()
		managed.Stop(time.Second)
		_ = errRead.Close()
	}()

	wsBaseURL, devtoolsPort, err := waitForDevToolsURLAndDrain(procCtx, errRead)
	if err != nil {
		_ = writePreviewJSON(ctx, clientWS, previewServerMsg{
			Type:  "error",
			Error: "Failed to start headless browser: " + err.Error(),
		})
		return err
	}
	// Register this Chromium instance's DevTools port globally so no peer port
	// discovery, port tunnel, proxy, or concurrent preview session can reach it.
	proxy.SetDebugPort(devtoolsPort)
	unregisterDevTools := device.RegisterInternalPort(devtoolsPort)
	defer unregisterDevTools()

	allBlockedPorts := append(append([]int{}, opts.BlockedPorts...), devtoolsPort, proxy.Port())
	if resolved, authErr := authorizeURL(procCtx, initialURL, devtoolsPort, proxy.Port()); authErr != nil {
		_ = writePreviewJSON(ctx, clientWS, previewServerMsg{
			Type:  "error",
			Error: authErr.Error(),
		})
		return authErr
	} else {
		initialURL = resolved
	}

	pageWSURL, err := findFirstPageWSURL(procCtx, wsBaseURL)
	if err != nil {
		_ = writePreviewJSON(ctx, clientWS, previewServerMsg{
			Type:  "error",
			Error: "Failed to attach DevTools page target: " + err.Error(),
		})
		return err
	}

	cdpConn, _, err := websocket.Dial(procCtx, pageWSURL, nil)
	if err != nil {
		return err
	}
	defer cdpConn.CloseNow()
	cdpConn.SetReadLimit(32 << 20)
	clientWS.SetReadLimit(4 << 20)

	sess := &cdpPreviewSession{
		cdp:          cdpConn,
		client:       clientWS,
		pending:      map[int64]chan cdpReply{},
		width:        width,
		height:       height,
		curURL:       initialURL,
		blockedPorts: allBlockedPorts,
		authorizeURL: func(checkCtx context.Context, raw string) (string, error) {
			return authorizeURL(checkCtx, raw, devtoolsPort, proxy.Port())
		},
	}

	readErr := make(chan error, 1)
	go func() {
		readErr <- sess.readCDPLoop(procCtx)
	}()

	if err := sess.bootstrap(procCtx, initialURL, width, height); err != nil {
		_ = writePreviewJSON(ctx, clientWS, previewServerMsg{Type: "error", Error: err.Error()})
		return err
	}

	clientErr := make(chan error, 1)
	go func() {
		for {
			_, raw, err := clientWS.Read(procCtx)
			if err != nil {
				clientErr <- err
				return
			}
			var msg previewClientMsg
			if json.Unmarshal(raw, &msg) != nil {
				continue
			}
			sess.handleClientMsg(procCtx, msg)
		}
	}()

	select {
	case err := <-clientErr:
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	case err := <-readErr:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func waitForDevToolsURLAndDrain(ctx context.Context, stderr io.Reader) (string, int, error) {
	ch := make(chan string, 1)
	go func() {
		r := bufio.NewReader(stderr)
		found := false
		for {
			line, err := r.ReadString('\n')
			if !found && strings.Contains(line, "ws://127.0.0.1:") {
				idx := strings.Index(line, "ws://127.0.0.1:")
				wsURL := strings.Fields(line[idx:])[0]
				found = true
				select {
				case ch <- wsURL:
				default:
				}
				// Continue draining remaining stderr with io.Copy so Chromium never blocks!
				_, _ = io.Copy(io.Discard, r)
				return
			}
			if err != nil {
				return
			}
		}
	}()
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	select {
	case wsURL := <-ch:
		u, err := url.Parse(wsURL)
		if err != nil {
			return "", 0, err
		}
		port, _ := strconv.Atoi(u.Port())
		return wsURL, port, nil
	case <-timer.C:
		return "", 0, errors.New("timed out waiting for DevTools port")
	case <-ctx.Done():
		return "", 0, ctx.Err()
	}
}

func findFirstPageWSURL(ctx context.Context, browserWSURL string) (string, error) {
	u, err := url.Parse(browserWSURL)
	if err != nil {
		return "", err
	}
	listURL := fmt.Sprintf("http://%s/json/list", u.Host)
	client := &http.Client{Timeout: 3 * time.Second}
	for range 12 {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
		resp, err := client.Do(req)
		if err == nil {
			var targets []struct {
				Type                 string `json:"type"`
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&targets)
			resp.Body.Close()
			for _, t := range targets {
				if t.Type == "page" && t.WebSocketDebuggerURL != "" {
					return t.WebSocketDebuggerURL, nil
				}
			}
		}
		select {
		case <-time.After(150 * time.Millisecond):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return "", errors.New("no DevTools page target available")
}

type cdpReply struct {
	result json.RawMessage
	errMsg string
}

const fetchPortAuthCacheTTL = 2 * time.Second

type proxyPortAuthEntry struct {
	done        chan struct{}
	connectHost string
	allowed     bool
	reason      string
	expiresAt   time.Time
}

// previewLoopbackProxy enforces loopback-only host/port authorization for every
// Chromium network request (HTTP, HTTPS CONNECT, WebSocket, Service Worker,
// Shared Worker, and popups) when Chromium runs with --proxy-bypass-list=<-loopback>.
type previewLoopbackProxy struct {
	ctx            context.Context
	cancel         context.CancelFunc
	listener       net.Listener
	unregisterPort func()
	server         *http.Server
	transport      *http.Transport
	dialer         *net.Dialer
	proxyPort      int
	debugPort      atomic.Int32
	blockedPorts   []int
	authorizePort  func(ctx context.Context, port int) (connectHost string, allowed bool, reason string)
	authCacheMu    sync.Mutex
	authCache      map[int]*proxyPortAuthEntry
	closeOnce      sync.Once
}

func startPreviewLoopbackProxy(opts PreviewOptions) (*previewLoopbackProxy, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	tcpAddr, ok := l.Addr().(*net.TCPAddr)
	if !ok || tcpAddr.Port <= 0 {
		_ = l.Close()
		return nil, errors.New("preview proxy listener missing TCP port")
	}
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	proxyCtx, proxyCancel := context.WithCancel(context.Background())
	p := &previewLoopbackProxy{
		ctx:            proxyCtx,
		cancel:         proxyCancel,
		listener:       l,
		unregisterPort: device.RegisterInternalAddr(l.Addr()),
		dialer:         dialer,
		transport: &http.Transport{
			Proxy:              nil,
			DialContext:        dialer.DialContext,
			DisableCompression: true,
			ForceAttemptHTTP2:  false,
			IdleConnTimeout:    30 * time.Second,
		},
		proxyPort:     tcpAddr.Port,
		blockedPorts:  append([]int(nil), opts.BlockedPorts...),
		authorizePort: opts.AuthorizePort,
		authCache:     map[int]*proxyPortAuthEntry{},
	}
	p.server = &http.Server{
		Handler:           p,
		BaseContext:       func(net.Listener) context.Context { return proxyCtx },
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	go func() {
		_ = p.server.Serve(l)
	}()
	return p, nil
}

func (p *previewLoopbackProxy) Addr() string {
	return p.listener.Addr().String()
}

func (p *previewLoopbackProxy) Port() int {
	return p.proxyPort
}

func (p *previewLoopbackProxy) SetDebugPort(port int) {
	p.debugPort.Store(int32(port))
}

func (p *previewLoopbackProxy) Close() error {
	var err error
	p.closeOnce.Do(func() {
		if p.cancel != nil {
			p.cancel()
		}
		if p.unregisterPort != nil {
			p.unregisterPort()
		}
		if p.server != nil {
			err = p.server.Close()
		}
		if p.listener != nil {
			_ = p.listener.Close()
		}
		if p.transport != nil {
			p.transport.CloseIdleConnections()
		}
	})
	return err
}

func isPreviewLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func (p *previewLoopbackProxy) authorizePortCached(ctx context.Context, port int) (string, bool, string) {
	now := time.Now()
	p.authCacheMu.Lock()
	if p.authCache == nil {
		p.authCache = map[int]*proxyPortAuthEntry{}
	}
	if entry, exists := p.authCache[port]; exists {
		select {
		case <-entry.done:
			if now.Before(entry.expiresAt) {
				ch, al, rs := entry.connectHost, entry.allowed, entry.reason
				p.authCacheMu.Unlock()
				return ch, al, rs
			}
		default:
			p.authCacheMu.Unlock()
			select {
			case <-entry.done:
				return entry.connectHost, entry.allowed, entry.reason
			case <-ctx.Done():
				return "", false, ctx.Err().Error()
			}
		}
	}
	entry := &proxyPortAuthEntry{done: make(chan struct{})}
	p.authCache[port] = entry
	p.authCacheMu.Unlock()

	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	if p.authorizePort != nil {
		entry.connectHost, entry.allowed, entry.reason = p.authorizePort(checkCtx, port)
		if !entry.allowed && entry.reason == "" {
			entry.reason = "Navigation to this loopback port is forbidden"
		}
	} else {
		if host, ok := device.ResolveListeningLoopbackHost(checkCtx, port, ""); ok {
			entry.connectHost = host
		}
		entry.allowed = true
	}
	cancel()

	if ctx.Err() == nil {
		entry.expiresAt = time.Now().Add(fetchPortAuthCacheTTL)
	}
	close(entry.done)
	return entry.connectHost, entry.allowed, entry.reason
}

func (p *previewLoopbackProxy) authorizeTarget(ctx context.Context, rawHost string, port int) (string, bool, string) {
	if port < 1 || port > 65535 || !isPreviewLoopbackHost(rawHost) {
		return "", false, "Remote preview only allows localhost / 127.0.0.1 / [::1] dev server URLs"
	}
	if port == p.proxyPort || device.IsInternalPort(port) {
		return "", false, "Remote preview blocks internal host ports"
	}
	if dbg := int(p.debugPort.Load()); dbg > 0 && port == dbg {
		return "", false, "Remote preview blocks internal host ports"
	}
	for _, bp := range p.blockedPorts {
		if bp > 0 && port == bp {
			return "", false, "Remote preview blocks internal host ports"
		}
	}
	connectHost, allowed, reason := p.authorizePortCached(ctx, port)
	if !allowed {
		return "", false, reason
	}
	dialHost := strings.TrimSpace(connectHost)
	if dialHost == "" {
		cleanHost := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(rawHost), "["), "]")
		if ip := net.ParseIP(cleanHost); ip != nil && ip.IsLoopback() {
			dialHost = ip.String()
		} else {
			dialHost = device.LoopbackHostIPv4
		}
	}
	return dialHost, true, ""
}

func (p *previewLoopbackProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.handleConnect(w, r)
		return
	}
	scheme := strings.ToLower(strings.TrimSpace(r.URL.Scheme))
	if scheme == "" {
		scheme = "http"
	}
	if scheme != "http" && scheme != "https" {
		http.Error(w, "Remote preview only allows http/https loopback requests", http.StatusForbidden)
		return
	}
	host := r.URL.Hostname()
	portStr := r.URL.Port()
	if host == "" {
		if h, ps, err := net.SplitHostPort(r.Host); err == nil {
			host, portStr = h, ps
		} else {
			host = r.Host
		}
	}
	port := 80
	if scheme == "https" {
		port = 443
	}
	if portStr != "" {
		parsed, err := strconv.Atoi(portStr)
		if err != nil || parsed < 1 || parsed > 65535 {
			http.Error(w, "Invalid target port", http.StatusForbidden)
			return
		}
		port = parsed
	}
	dialHost, allowed, reason := p.authorizeTarget(r.Context(), host, port)
	if !allowed {
		http.Error(w, reason, http.StatusForbidden)
		return
	}
	targetHostPort := net.JoinHostPort(dialHost, strconv.Itoa(port))
	origHost := r.Host
	if origHost == "" {
		origHost = r.URL.Host
	}
	rp := &httputil.ReverseProxy{
		Transport:     p.transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = scheme
			pr.Out.URL.Host = targetHostPort
			if origHost != "" {
				pr.Out.Host = origHost
			}
			pr.Out.Header.Del("Proxy-Connection")
			pr.Out.Header.Del("Proxy-Authorization")
			pr.Out.Header.Del("Proxy-Authenticate")
		},
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(rw, "Bad Gateway", http.StatusBadGateway)
		},
	}
	rp.ServeHTTP(w, r)
}

func (p *previewLoopbackProxy) handleConnect(w http.ResponseWriter, r *http.Request) {
	target := strings.TrimSpace(r.Host)
	if target == "" {
		target = strings.TrimSpace(r.URL.Host)
	}
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		http.Error(w, "Invalid CONNECT target", http.StatusBadRequest)
		return
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		http.Error(w, "Invalid CONNECT port", http.StatusForbidden)
		return
	}
	dialHost, allowed, reason := p.authorizeTarget(r.Context(), host, port)
	if !allowed {
		http.Error(w, reason, http.StatusForbidden)
		return
	}
	upConn, err := p.dialer.DialContext(r.Context(), "tcp", net.JoinHostPort(dialHost, strconv.Itoa(port)))
	if err != nil {
		http.Error(w, "Failed to reach local target", http.StatusBadGateway)
		return
	}
	clientConn, clientBuf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		_ = upConn.Close()
		http.Error(w, "Proxy hijack unavailable", http.StatusInternalServerError)
		return
	}
	defer clientConn.Close()
	defer upConn.Close()
	if p.ctx != nil {
		stopClose := context.AfterFunc(p.ctx, func() {
			_ = clientConn.Close()
			_ = upConn.Close()
		})
		defer stopClose()
		if p.ctx.Err() != nil {
			return
		}
	}

	if _, err := io.WriteString(clientConn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}

	var srcReader io.Reader = clientConn
	if clientBuf != nil && clientBuf.Reader.Buffered() > 0 {
		srcReader = io.MultiReader(clientBuf.Reader, clientConn)
	}
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upConn, srcReader)
		if tc, ok := upConn.(interface{ CloseWrite() error }); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(clientConn, upConn)
		if tc, ok := clientConn.(interface{ CloseWrite() error }); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	// Bound half-close drain so a stalled upstream/client cannot pin sockets
	// and copy goroutines indefinitely.
	drainTimer := time.NewTimer(5 * time.Second)
	select {
	case <-done:
		drainTimer.Stop()
	case <-drainTimer.C:
		_ = clientConn.Close()
		_ = upConn.Close()
		<-done
	}
}

type portAuthCacheEntry struct {
	done      chan struct{}
	allowed   bool
	reason    string
	expiresAt time.Time
}

type cdpPreviewSession struct {
	cdp          *websocket.Conn
	client       *websocket.Conn
	writeMu      sync.Mutex
	cdpMu        sync.Mutex
	seq          atomic.Int64
	pendingM     sync.Mutex
	pending      map[int64]chan cdpReply
	stateMu      sync.Mutex
	width        int
	height       int
	mobile       bool
	curURL       string
	curTitle     string
	picking      bool
	blockedPorts []int
	authorizeURL func(ctx context.Context, raw string) (string, error)
	authCacheMu  sync.Mutex
	authCache    map[int]*portAuthCacheEntry
	moveBusy     atomic.Bool
}

func (s *cdpPreviewSession) writeClient(ctx context.Context, typ websocket.MessageType, data []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	wCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return s.client.Write(wCtx, typ, data)
}

func (s *cdpPreviewSession) sendJSON(ctx context.Context, msg previewServerMsg) {
	b, err := json.Marshal(msg)
	if err != nil {
		return
	}
	_ = s.writeClient(ctx, websocket.MessageText, b)
}

func writePreviewJSON(ctx context.Context, ws *websocket.Conn, msg previewServerMsg) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	wCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return ws.Write(wCtx, websocket.MessageText, b)
}

func (s *cdpPreviewSession) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := s.seq.Add(1)
	ch := make(chan cdpReply, 1)
	s.pendingM.Lock()
	s.pending[id] = ch
	s.pendingM.Unlock()
	defer func() {
		s.pendingM.Lock()
		delete(s.pending, id)
		s.pendingM.Unlock()
	}()

	payload := map[string]any{"id": id, "method": method}
	if params != nil {
		payload["params"] = params
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	s.cdpMu.Lock()
	err = s.cdp.Write(ctx, websocket.MessageText, raw)
	s.cdpMu.Unlock()
	if err != nil {
		return nil, err
	}

	cCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	select {
	case rep := <-ch:
		if rep.errMsg != "" {
			return nil, errors.New(rep.errMsg)
		}
		return rep.result, nil
	case <-cCtx.Done():
		return nil, cCtx.Err()
	}
}

func (s *cdpPreviewSession) writeCDP(ctx context.Context, method string, params any) error {
	id := s.seq.Add(1)
	payload := map[string]any{"id": id, "method": method}
	if params != nil {
		payload["params"] = params
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	wCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	s.cdpMu.Lock()
	err = s.cdp.Write(wCtx, websocket.MessageText, raw)
	s.cdpMu.Unlock()
	return err
}

func (s *cdpPreviewSession) authorizeFetchRequest(ctx context.Context, rawURL string) (bool, string) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false, "Blocked empty request URL"
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false, "Blocked malformed request URL"
	}
	switch strings.ToLower(u.Scheme) {
	case "about":
		lower := strings.ToLower(trimmed)
		if lower == "about:blank" || lower == "about:srcdoc" {
			return true, ""
		}
		return false, "Remote preview only allows localhost / 127.0.0.1 / [::1] dev server URLs"
	case "data", "javascript":
		return true, ""
	case "blob":
		return s.authorizeBlobURL(ctx, trimmed)
	case "http", "https", "ws", "wss":
		checkURL := trimmed
		if strings.EqualFold(u.Scheme, "ws") {
			uCopy := *u
			uCopy.Scheme = "http"
			checkURL = uCopy.String()
		} else if strings.EqualFold(u.Scheme, "wss") {
			uCopy := *u
			uCopy.Scheme = "https"
			checkURL = uCopy.String()
		}
		if !IsLoopbackPreviewURL(checkURL, s.blockedPorts...) {
			return false, "Remote preview only allows localhost / 127.0.0.1 / [::1] dev server URLs"
		}
		port, _, isBlank, ok := parseLoopbackPreviewURL(checkURL)
		if !ok {
			return false, "Remote preview only allows localhost / 127.0.0.1 / [::1] dev server URLs"
		}
		if isBlank || s.authorizeURL == nil {
			return true, ""
		}
		return s.authorizeFetchPortCached(ctx, port, checkURL)
	default:
		return false, "Remote preview only allows localhost / 127.0.0.1 / [::1] dev server URLs"
	}
}

func (s *cdpPreviewSession) authorizeBlobURL(ctx context.Context, raw string) (bool, string) {
	inner := strings.TrimSpace(raw[len("blob:"):])
	if inner == "" {
		return false, "Blocked malformed blob URL"
	}
	lowerInner := strings.ToLower(inner)
	if lowerInner == "null" || strings.HasPrefix(lowerInner, "null/") {
		return true, ""
	}
	u, err := url.Parse(inner)
	if err != nil {
		return false, "Blocked malformed blob URL"
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false, "Remote preview only allows localhost / 127.0.0.1 / [::1] dev server URLs"
	}
	if !IsLoopbackPreviewURL(inner, s.blockedPorts...) {
		return false, "Remote preview only allows localhost / 127.0.0.1 / [::1] dev server URLs"
	}
	port, _, isBlank, ok := parseLoopbackPreviewURL(inner)
	if !ok {
		return false, "Remote preview only allows localhost / 127.0.0.1 / [::1] dev server URLs"
	}
	if isBlank || s.authorizeURL == nil {
		return true, ""
	}
	return s.authorizeFetchPortCached(ctx, port, inner)
}

func (s *cdpPreviewSession) authorizeNavigatedFrame(ctx context.Context, rawURL string, isSubframe bool) error {
	trimmed := strings.TrimSpace(rawURL)
	lower := strings.ToLower(trimmed)
	if isSubframe {
		if lower == "" ||
			lower == "about:blank" ||
			lower == "about:srcdoc" ||
			lower == "chrome-error://chromewebdata/" ||
			strings.HasPrefix(lower, "chrome-error://chromewebdata") ||
			strings.HasPrefix(lower, "data:") {
			return nil
		}
		if strings.HasPrefix(lower, "blob:") {
			if allowed, reason := s.authorizeBlobURL(ctx, trimmed); !allowed {
				if reason == "" {
					reason = "Blocked unauthorized blob subframe"
				}
				return errors.New(reason)
			}
			return nil
		}
	}
	if s.authorizeURL != nil {
		_, err := s.authorizeURL(ctx, trimmed)
		return err
	}
	if !IsLoopbackPreviewURL(trimmed, s.blockedPorts...) {
		return errors.New("Blocked navigation outside localhost")
	}
	return nil
}

func (s *cdpPreviewSession) authorizeFetchPortCached(ctx context.Context, port int, checkURL string) (bool, string) {
	now := time.Now()
	s.authCacheMu.Lock()
	if s.authCache == nil {
		s.authCache = map[int]*portAuthCacheEntry{}
	}
	if entry, exists := s.authCache[port]; exists {
		select {
		case <-entry.done:
			if now.Before(entry.expiresAt) {
				allowed, reason := entry.allowed, entry.reason
				s.authCacheMu.Unlock()
				return allowed, reason
			}
		default:
			s.authCacheMu.Unlock()
			select {
			case <-entry.done:
				return entry.allowed, entry.reason
			case <-ctx.Done():
				return false, ctx.Err().Error()
			}
		}
	}
	entry := &portAuthCacheEntry{done: make(chan struct{})}
	s.authCache[port] = entry
	s.authCacheMu.Unlock()

	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	_, err := s.authorizeURL(checkCtx, checkURL)
	cancel()

	if err == nil {
		entry.allowed = true
	} else {
		entry.allowed = false
		entry.reason = err.Error()
	}
	if ctx.Err() == nil {
		entry.expiresAt = time.Now().Add(fetchPortAuthCacheTTL)
	}
	close(entry.done)
	return entry.allowed, entry.reason
}

func (s *cdpPreviewSession) handleFetchRequestPaused(ctx context.Context, requestID, reqURL, resourceType string) {
	allowed, reason := s.authorizeFetchRequest(ctx, reqURL)
	if allowed {
		_ = s.writeCDP(ctx, "Fetch.continueRequest", map[string]any{"requestId": requestID})
		return
	}
	_ = s.writeCDP(ctx, "Fetch.failRequest", map[string]any{
		"requestId":   requestID,
		"errorReason": "BlockedByClient",
	})
	if resourceType == "Document" && reason != "" && s.client != nil {
		s.sendJSON(ctx, previewServerMsg{Type: "error", Error: reason})
	}
}

func (s *cdpPreviewSession) bootstrap(ctx context.Context, initialURL string, width, height int) error {
	_, _ = s.call(ctx, "Page.enable", nil)
	_, _ = s.call(ctx, "Runtime.enable", nil)
	if _, err := s.call(ctx, "Fetch.enable", map[string]any{
		"patterns": []map[string]any{
			{"urlPattern": "*", "requestStage": "Request"},
		},
	}); err != nil {
		return fmt.Errorf("failed to enable request authorization filter: %w", err)
	}
	_, _ = s.call(ctx, "Runtime.addBinding", map[string]any{"name": "__leverPickElement"})
	_, _ = s.call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width":             width,
		"height":            height,
		"deviceScaleFactor": 1,
		"mobile":            false,
	})
	_, _ = s.call(ctx, "Page.startScreencast", map[string]any{
		"format":        "jpeg",
		"quality":       72,
		"maxWidth":      width,
		"maxHeight":     height,
		"everyNthFrame": 1,
	})
	if initialURL != "" && initialURL != "about:blank" {
		_, _ = s.call(ctx, "Page.navigate", map[string]any{"url": initialURL})
	}
	s.sendJSON(ctx, previewServerMsg{Type: "ready", URL: initialURL, Width: width, Height: height})
	return nil
}

func (s *cdpPreviewSession) readCDPLoop(ctx context.Context) error {
	for {
		_, raw, err := s.cdp.Read(ctx)
		if err != nil {
			return err
		}
		var env struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &env) != nil {
			continue
		}
		if env.ID > 0 {
			s.pendingM.Lock()
			ch := s.pending[env.ID]
			s.pendingM.Unlock()
			if ch != nil {
				rep := cdpReply{result: env.Result}
				if env.Error != nil {
					rep.errMsg = env.Error.Message
				}
				select {
				case ch <- rep:
				default:
				}
			}
			continue
		}
		switch env.Method {
		case "Page.screencastFrame":
			var frame struct {
				Data      string `json:"data"`
				SessionID int64  `json:"sessionId"`
			}
			if json.Unmarshal(env.Params, &frame) == nil {
				go func(sid int64) {
					_, _ = s.call(ctx, "Page.screencastFrameAck", map[string]any{"sessionId": sid})
				}(frame.SessionID)
				if jpg, err := base64.StdEncoding.DecodeString(frame.Data); err == nil && len(jpg) > 0 {
					buf := make([]byte, 1+len(jpg))
					buf[0] = 0x01
					copy(buf[1:], jpg)
					_ = s.writeClient(ctx, websocket.MessageBinary, buf)
				}
			}
		case "Page.javascriptDialogOpening":
			// Auto-dismiss modal alert/confirm/prompt so page JS never stalls CDP.
			go func() {
				_, _ = s.call(ctx, "Page.handleJavaScriptDialog", map[string]any{"accept": false})
			}()
		case "Fetch.requestPaused":
			var paused struct {
				RequestID    string `json:"requestId"`
				ResourceType string `json:"resourceType"`
				Request      struct {
					URL string `json:"url"`
				} `json:"request"`
			}
			if json.Unmarshal(env.Params, &paused) == nil && paused.RequestID != "" {
				go s.handleFetchRequestPaused(ctx, paused.RequestID, paused.Request.URL, paused.ResourceType)
			}
		case "Page.frameNavigated":
			var nav struct {
				Frame struct {
					ID       string `json:"id"`
					ParentID string `json:"parentId"`
					URL      string `json:"url"`
				} `json:"frame"`
			}
			if json.Unmarshal(env.Params, &nav) == nil && nav.Frame.URL != "" {
				isSubframe := nav.Frame.ParentID != ""
				navErr := s.authorizeNavigatedFrame(ctx, nav.Frame.URL, isSubframe)
				if navErr != nil {
					if isSubframe {
						go func(frameID string) {
							if frameID != "" {
								_, _ = s.call(ctx, "Page.navigate", map[string]any{
									"frameId": frameID,
									"url":     "about:blank",
								})
							}
						}(nav.Frame.ID)
					} else {
						go func(msg string) {
							_, _ = s.call(ctx, "Page.stopLoading", nil)
							_, _ = s.call(ctx, "Page.navigate", map[string]any{"url": "about:blank"})
							if s.client != nil {
								s.sendJSON(ctx, previewServerMsg{Type: "error", Error: msg})
							}
						}(navErr.Error())
					}
					continue
				}
				if !isSubframe {
					s.stateMu.Lock()
					s.curURL = nav.Frame.URL
					s.stateMu.Unlock()
					go s.emitLocation(ctx)
				}
			}
		case "Page.loadEventFired":
			go s.emitLocation(ctx)
		case "Runtime.bindingCalled":
			var bind struct {
				Name    string `json:"name"`
				Payload string `json:"payload"`
			}
			if json.Unmarshal(env.Params, &bind) == nil && bind.Name == "__leverPickElement" {
				var el PreviewElement
				if json.Unmarshal([]byte(bind.Payload), &el) == nil {
					s.stateMu.Lock()
					s.picking = false
					if el.URL == "" {
						el.URL = s.curURL
					}
					s.stateMu.Unlock()
					s.sendJSON(ctx, previewServerMsg{Type: "picked", Element: &el})
				}
			}
		}
	}
}

func (s *cdpPreviewSession) emitLocation(ctx context.Context) {
	res, err := s.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    `JSON.stringify({url: location.href, title: document.title || ""})`,
		"returnByValue": true,
	})
	if err != nil {
		return
	}
	var eval struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if json.Unmarshal(res, &eval) != nil || eval.Result.Value == "" {
		return
	}
	var loc struct {
		URL   string `json:"url"`
		Title string `json:"title"`
	}
	if json.Unmarshal([]byte(eval.Result.Value), &loc) != nil {
		return
	}
	s.stateMu.Lock()
	s.curURL = loc.URL
	s.curTitle = loc.Title
	w, h := s.width, s.height
	s.stateMu.Unlock()
	s.sendJSON(ctx, previewServerMsg{
		Type:   "state",
		URL:    loc.URL,
		Title:  loc.Title,
		Width:  w,
		Height: h,
	})
}

func (s *cdpPreviewSession) handleClientMsg(ctx context.Context, msg previewClientMsg) {
	switch msg.Type {
	case "navigate":
		target := strings.TrimSpace(msg.URL)
		if s.authorizeURL != nil {
			resolved, err := s.authorizeURL(ctx, target)
			if err != nil {
				s.sendJSON(ctx, previewServerMsg{Type: "error", Error: err.Error()})
				return
			}
			target = resolved
		} else if !IsLoopbackPreviewURL(target, s.blockedPorts...) {
			s.sendJSON(ctx, previewServerMsg{Type: "error", Error: "Only localhost / 127.0.0.1 / [::1] dev server URLs are allowed in remote preview"})
			return
		}
		go func() {
			_, _ = s.call(ctx, "Page.navigate", map[string]any{"url": target})
		}()
	case "reload":
		go func() { _, _ = s.call(ctx, "Page.reload", nil) }()
	case "back":
		go func() { _, _ = s.call(ctx, "Runtime.evaluate", map[string]any{"expression": "history.back()"}) }()
	case "forward":
		go func() { _, _ = s.call(ctx, "Runtime.evaluate", map[string]any{"expression": "history.forward()"}) }()
	case "resize":
		w, h, mobile := msg.Width, msg.Height, msg.Mobile
		if w < 240 || w > 2560 {
			w = 1280
		}
		if h < 240 || h > 2560 {
			h = 800
		}
		s.stateMu.Lock()
		s.width, s.height, s.mobile = w, h, mobile
		s.stateMu.Unlock()
		go func() {
			_, _ = s.call(ctx, "Page.stopScreencast", nil)
			_, _ = s.call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{
				"width":             w,
				"height":            h,
				"deviceScaleFactor": 1,
				"mobile":            mobile,
			})
			_, _ = s.call(ctx, "Page.startScreencast", map[string]any{
				"format":        "jpeg",
				"quality":       72,
				"maxWidth":      w,
				"maxHeight":     h,
				"everyNthFrame": 1,
			})
		}()
	case "mouse":
		params := map[string]any{
			"type": msg.Action,
			"x":    msg.X,
			"y":    msg.Y,
		}
		if msg.Button != "" {
			params["button"] = msg.Button
		}
		if msg.ClickCnt > 0 {
			params["clickCount"] = msg.ClickCnt
		}
		if msg.Action == "mouseWheel" {
			params["deltaX"] = msg.DeltaX
			params["deltaY"] = msg.DeltaY
		}
		if msg.Action == "mouseMoved" {
			if !s.moveBusy.CompareAndSwap(false, true) {
				return
			}
			go func() {
				defer s.moveBusy.Store(false)
				_, _ = s.call(ctx, "Input.dispatchMouseEvent", params)
			}()
			return
		}
		go func() {
			_, _ = s.call(ctx, "Input.dispatchMouseEvent", params)
		}()
	case "key":
		params := map[string]any{
			"type": msg.Action,
			"key":  msg.Key,
			"code": msg.Code,
		}
		if msg.KeyCode > 0 {
			params["windowsVirtualKeyCode"] = msg.KeyCode
			params["nativeVirtualKeyCode"] = msg.KeyCode
		}
		text := msg.Text
		if text == "" && msg.Action == "keyDown" && msg.Key == "Enter" {
			text = "\r"
		}
		if text != "" {
			params["text"] = text
		}
		go func() {
			_, _ = s.call(ctx, "Input.dispatchKeyEvent", params)
		}()
	case "screenshot":
		go func() {
			res, err := s.call(ctx, "Page.captureScreenshot", map[string]any{"format": "png"})
			if err != nil {
				s.sendJSON(ctx, previewServerMsg{Type: "error", Error: "Screenshot failed: " + err.Error()})
				return
			}
			var shot struct {
				Data string `json:"data"`
			}
			if json.Unmarshal(res, &shot) == nil && shot.Data != "" {
				s.sendJSON(ctx, previewServerMsg{
					Type:    "screenshot",
					DataURL: "data:image/png;base64," + shot.Data,
				})
			}
		}()
	case "pick":
		s.stateMu.Lock()
		s.picking = true
		s.stateMu.Unlock()
		go func() {
			_, _ = s.call(ctx, "Runtime.evaluate", map[string]any{"expression": pickOverlayScript})
		}()
	case "cancelPick":
		s.stateMu.Lock()
		s.picking = false
		s.stateMu.Unlock()
		go func() {
			_, _ = s.call(ctx, "Runtime.evaluate", map[string]any{"expression": "window.__leverCancelPick && window.__leverCancelPick()"})
		}()
	}
}

const pickOverlayScript = `(() => {
  if (window.__leverCancelPick) window.__leverCancelPick();
  const box = document.createElement('div');
  box.style.cssText = 'position:fixed;pointer-events:none;z-index:2147483647;border:2px solid #2563eb;background:rgba(37,99,235,0.12);border-radius:3px;transition:all 40ms ease;';
  document.documentElement.appendChild(box);
  const selectorFor = (el) => {
    if (!el || el.nodeType !== 1) return '';
    if (el.id) return '#' + CSS.escape(el.id);
    const parts = [];
    let cur = el;
    while (cur && cur.nodeType === 1 && parts.length < 4) {
      let s = cur.tagName.toLowerCase();
      if (cur.classList && cur.classList.length) {
        s += '.' + Array.from(cur.classList).slice(0, 2).map(c => CSS.escape(c)).join('.');
      }
      parts.unshift(s);
      cur = cur.parentElement;
    }
    return parts.join(' > ');
  };
  const onMove = (e) => {
    const el = document.elementFromPoint(e.clientX, e.clientY);
    if (!el || el === box) return;
    const r = el.getBoundingClientRect();
    box.style.left = r.left + 'px';
    box.style.top = r.top + 'px';
    box.style.width = r.width + 'px';
    box.style.height = r.height + 'px';
  };
  const cleanup = () => {
    document.removeEventListener('mousemove', onMove, true);
    document.removeEventListener('click', onClick, true);
    box.remove();
    delete window.__leverCancelPick;
  };
  const onClick = (e) => {
    e.preventDefault();
    e.stopPropagation();
    const el = document.elementFromPoint(e.clientX, e.clientY);
    cleanup();
    if (el && typeof window.__leverPickElement === 'function') {
      window.__leverPickElement(JSON.stringify({
        url: location.href,
        tag: el.tagName.toLowerCase(),
        text: (el.innerText || el.textContent || '').trim().replace(/\s+/g, ' ').slice(0, 120),
        selector: selectorFor(el)
      }));
    }
  };
  window.__leverCancelPick = cleanup;
  document.addEventListener('mousemove', onMove, true);
  document.addEventListener('click', onClick, true);
})()`
