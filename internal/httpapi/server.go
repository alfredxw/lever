package httpapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lever/internal/app"
	"lever/internal/device"
	"lever/internal/eventstream"
	"lever/internal/localstats"
	"lever/internal/model"
	"lever/internal/plugin"
	"lever/internal/provider"
	"lever/internal/realtime"
	"lever/internal/remote"
	"lever/internal/remoteproto"
	"lever/internal/store"
	"lever/internal/workspace"
)

type Server struct {
	OnStop           context.CancelFunc
	Remote           *remote.Host
	Realtime         *realtime.Broker
	realtimeCancel   context.CancelFunc
	Works            http.Handler // Works and Automations routes shared with paired devices.
	App              *app.App
	HTTP             *http.Server
	URL, Token       string
	listener         net.Listener
	unregisterPort   func()
	serverCtx        context.Context
	serverCancel     context.CancelFunc
	realtimeDone     chan struct{}
	renderer         atomic.Pointer[devRenderer]
	localCLI         *http.Server
	localCLICancel   context.CancelFunc
	cliOperatorToken string
	cliAPI           *http.ServeMux
	pluginViews      *pluginViewManager
	htmlPreviews     *htmlPreviewServer
	workspaceWatch   *workspaceWatchManager
}

type devRenderer struct {
	origin string
	host   string
	proxy  *httputil.ReverseProxy
}

// SetDevOrigin updates Vite's address when a development desktop reconnects.
func (s *Server) SetDevOrigin(origin string) error {
	if origin == "" {
		s.renderer.Store(nil)
		return nil
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("development origin must be a loopback HTTP origin")
	}
	s.renderer.Store(&devRenderer{origin: origin, host: u.Host, proxy: &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(u)
		p.Out.Header.Del("Cookie")
		p.Out.Header.Del("Authorization")
	}}})
	return nil
}

func (s *Server) baseContext() context.Context {
	if s != nil && s.serverCtx != nil {
		return s.serverCtx
	}
	return context.Background()
}

func (s *Server) allowsOrigin(origin string) bool {
	renderer := s.renderer.Load()
	return origin == "" || origin == s.URL || (renderer != nil && origin == renderer.origin)
}

func New(a *app.App, address, devOrigin string, assets fs.FS) (*Server, error) {
	baseParent := context.Background()
	if a != nil && a.Context() != nil {
		baseParent = a.Context()
	}
	serverCtx, serverCancel := context.WithCancel(baseParent)
	s := &Server{App: a, Token: app.ID() + app.ID(), serverCtx: serverCtx, serverCancel: serverCancel}
	if err := s.SetDevOrigin(devOrigin); err != nil {
		serverCancel()
		return nil, err
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		serverCancel()
		return nil, err
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		serverCancel()
		return nil, errors.New("Lever currently listens only on a loopback address")
	}
	l, err := net.Listen("tcp", address)
	if err != nil {
		serverCancel()
		return nil, err
	}
	s.unregisterPort = device.RegisterInternalAddr(l.Addr())
	loopbackHost := ip.String()
	if err := s.initPluginViews(loopbackHost); err != nil {
		s.unregisterPort()
		_ = l.Close()
		serverCancel()
		return nil, err
	}
	if err := s.initHTMLPreviews(loopbackHost); err != nil {
		_ = s.closePluginViews(context.Background())
		s.unregisterPort()
		_ = l.Close()
		serverCancel()
		return nil, err
	}
	works := http.NewServeMux()
	s.worksRoutes(works)
	s.Works = works
	s.Remote = remote.Start(a, works)
	a.SetRemoteCollaborator(s.Remote)
	a.SetRemoteFileTransferer(s.Remote)
	s.URL, s.listener = "http://"+l.Addr().String(), l
	a.URL = s.URL
	s.workspaceWatch = newWorkspaceWatchManager(s)
	if broker, rtErr := realtime.New(realtime.Config{
		CheckOrigin:   func(r *http.Request) bool { return s.allowsOrigin(r.Header.Get("Origin")) },
		OnSubscribe:   func(_ context.Context, _, channel string) { s.workspaceWatch.onSubscribe(channel) },
		OnUnsubscribe: func(_ context.Context, _, channel string) { s.workspaceWatch.onUnsubscribe(channel) },
	}); rtErr == nil {
		rtCtx, rtCancel := context.WithCancel(serverCtx)
		rtDone := make(chan struct{})
		s.Realtime = broker
		s.realtimeCancel = rtCancel
		s.realtimeDone = rtDone
		s.Remote.SetLocalRealtimeBroker(broker)
		go func() {
			defer close(rtDone)
			realtime.BridgeStore(rtCtx, a.Store, broker, realtime.BridgeOptions{})
		}()
	} else {
		slog.Error("initialize realtime broker", "error", rtErr)
	}
	a.StartChannels()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/pair", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Token string `json:"token"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		if subtle.ConstantTimeCompare([]byte(input.Token), []byte(s.Token)) != 1 {
			http.Error(w, "Invalid pairing token", 401)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "lever_session", Value: s.Token, Path: "/api", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		respond(w, map[string]bool{"paired": true}, nil)
	})
	api := http.NewServeMux()
	api.Handle("POST /api/remote", s.Remote.Handler())
	api.HandleFunc("GET /api/nodes", func(w http.ResponseWriter, _ *http.Request) { respond(w, s.Remote.Nodes(), nil) })
	api.HandleFunc("GET /api/attention/summary", s.attentionSummary)
	for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
		api.HandleFunc(method+" /api/nodes/{node}/{route...}", func(w http.ResponseWriter, r *http.Request) {
			if r.PathValue("node") == a.Store.DeviceID {
				path := r.PathValue("route")
				if path == "" || strings.HasPrefix(path, "nodes/") || strings.Contains(path, "..") {
					http.NotFound(w, r)
					return
				}
				clone := r.Clone(r.Context())
				clone.URL.Path = "/api/" + path
				clone.URL.RawPath = ""
				if path == "overview" || path == "events" {
					v := clone.URL.Query()
					v.Set("scope", "local")
					clone.URL.RawQuery = v.Encode()
				}
				api.ServeHTTP(w, clone)
				return
			}
			s.Remote.RouteNodeWithOptions(w, r, remoteproto.PeerProxyOptions{
				OnHTMLPreviewRedirect: func(peerPrefix, escapedAsset string) (string, bool) {
					return s.issueHTMLPreviewURL(r, htmlPreviewSession{
						nodeID:     r.PathValue("node"),
						peerPrefix: peerPrefix,
					}, escapedAsset)
				},
			})
		})
	}
	s.routes(api)
	s.cliAPI = api
	s.channelRoutes(api)
	s.resourceRoutes(api)
	s.analyticsRoutes(api)
	s.diagnosticsRoutes(api)
	mux.Handle("/api/", s.auth(s.gzipMiddleware(s.analyticsMiddleware(api))))
	mux.HandleFunc("POST "+automationHook+"{id}", s.receiveAutomationEvent)
	mux.HandleFunc("/mcp", a.MCP)
	mux.HandleFunc("/mcp/hub", a.MCPHubGateway)
	mux.HandleFunc("/mcp/s/{id}", a.MCPServerGateway)
	s.mountAgentCLIRoutes(mux)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Keep the desktop's origin, cookies and native bridge stable while
		// forwarding frontend resources and the HMR WebSocket to Vite.
		if renderer := s.renderer.Load(); renderer != nil {
			renderer.proxy.ServeHTTP(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		frameSrc := "'self'"
		if origin := s.isolatedFrameSrc(); origin != "" {
			frameSrc += " " + origin
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data: https:; media-src 'self' blob:; font-src 'self' data:; connect-src 'self'; worker-src 'self' blob:; frame-src "+frameSrc+"; frame-ancestors 'none'")
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}
		if _, err := fs.Stat(assets, path); err != nil {
			r.URL.Path = "/"
			w.Header().Set("Cache-Control", "no-cache")
		} else if strings.HasPrefix(path, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else if path == "index.html" || strings.HasSuffix(path, ".html") {
			w.Header().Set("Cache-Control", "no-cache")
		}
		http.FileServerFS(assets).ServeHTTP(w, r)
	})
	s.HTTP = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Host validation prevents DNS rebinding. Native runtimes omit Origin.
		renderer := s.renderer.Load()
		if r.Host != l.Addr().String() && (renderer == nil || r.Host != renderer.host) {
			http.Error(w, "Unexpected host", 403)
			return
		}
		if !s.allowsOrigin(r.Header.Get("Origin")) {
			http.Error(w, "Unexpected origin", 403)
			return
		}
		mux.ServeHTTP(w, r)
	}), BaseContext: func(net.Listener) context.Context { return s.baseContext() }, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	return s, nil
}

func (s *Server) Serve() error {
	s.App.StartRestartRecovery()
	s.App.StartAutomations()
	s.App.StartPRWatches()
	s.App.StartRemoteDelegationFollower()
	if s.pluginViews != nil {
		defer func() {
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.closePluginViews(closeCtx)
		}()
	}
	if s.htmlPreviews != nil {
		go func() {
			_ = s.htmlPreviews.http.Serve(s.htmlPreviews.listener)
		}()
		defer func() {
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.closeHTMLPreviews(closeCtx)
		}()
	}
	return s.HTTP.Serve(s.listener)
}
func (s *Server) Close(ctx context.Context) error {
	if s.serverCancel != nil {
		s.serverCancel()
	}
	if s.workspaceWatch != nil {
		s.workspaceWatch.close()
	}
	if s.realtimeCancel != nil {
		s.realtimeCancel()
	}
	if s.realtimeDone != nil {
		select {
		case <-s.realtimeDone:
		case <-ctx.Done():
		}
	}
	if s.Realtime != nil {
		_ = s.Realtime.Close(ctx)
	}
	if s.Remote != nil {
		s.Remote.Close()
	}
	err := s.HTTP.Shutdown(ctx)
	if err != nil {
		_ = s.HTTP.Close()
	}
	// The listener may already be bound before Serve registers it with HTTP.
	if closeErr := s.listener.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
		err = errors.Join(err, closeErr)
	}
	if s.unregisterPort != nil {
		s.unregisterPort()
	}
	if pvErr := s.closePluginViews(ctx); pvErr != nil {
		err = errors.Join(err, pvErr)
	}
	if hpErr := s.closeHTMLPreviews(ctx); hpErr != nil {
		err = errors.Join(err, hpErr)
	}
	return err
}
func (s *Server) PairURL() string { return s.URL + "/#token=" + s.Token }

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == "" {
			if c, err := r.Cookie("lever_session"); err == nil {
				site := r.Header.Get("Sec-Fetch-Site")
				renderer := s.renderer.Load()
				devSameSite := site == "same-site" && renderer != nil && r.Header.Get("Origin") == renderer.origin
				if site == "cross-site" || (site == "same-site" && !devSameSite) {
					http.Error(w, "Cross-origin cookie auth rejected", http.StatusForbidden)
					return
				}
				token = c.Value
			}
		}
		if subtle.ConstantTimeCompare([]byte(token), []byte(s.Token)) != 1 {
			http.Error(w, "Open Lever using the local pairing link", 401)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func read(w http.ResponseWriter, r *http.Request, v any) error {
	return readLimit(w, r, v, 2<<20)
}

func readLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return &app.Error{Status: 400, Message: err.Error()}
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return &app.Error{Status: 400, Message: "Expected one JSON object"}
	}
	return nil
}

func readOptionalLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return &app.Error{Status: 400, Message: err.Error()}
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return &app.Error{Status: 400, Message: "Expected one JSON object"}
	}
	return nil
}
const gzipMinBytes = 2048

var jsonBufPool = sync.Pool{
	New: func() any { return bytes.NewBuffer(make([]byte, 0, 4096)) },
}

var gzipWriterPool = sync.Pool{
	New: func() any {
		gw, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return gw
	},
}

func isStreamingOrUpgradePath(r *http.Request) bool {
	if r.Header.Get("Upgrade") != "" || r.Method == http.MethodHead {
		return true
	}
	p := r.URL.Path
	if p == "/api/events" || p == "/api/realtime" || strings.HasSuffix(p, "/events") || strings.HasSuffix(p, "/realtime") {
		return true
	}
	if strings.HasSuffix(p, "/terminal") || strings.HasSuffix(p, "/shell") || strings.HasSuffix(p, "/connect") {
		return true
	}
	return false
}

type gzipResponseWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	decided     bool
	compress    bool
	buf         *bytes.Buffer
	gz          *gzip.Writer
}

func (g *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.ResponseWriter
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.status = code
	g.wroteHeader = true
	if !g.eligible() {
		g.decided = true
		g.ResponseWriter.WriteHeader(code)
	}
}

func (g *gzipResponseWriter) eligible() bool {
	if g.status == http.StatusNoContent || g.status == http.StatusNotModified || (g.status >= 100 && g.status < 200) {
		return false
	}
	h := g.Header()
	if h.Get("Content-Encoding") != "" {
		return false
	}
	ct := h.Get("Content-Type")
	return strings.HasPrefix(ct, "application/json")
}

func (g *gzipResponseWriter) startGzip() error {
	g.decided = true
	g.compress = true
	h := g.Header()
	h.Del("Content-Length")
	h.Set("Content-Encoding", "gzip")
	h.Add("Vary", "Accept-Encoding")
	if g.status == 0 {
		g.status = http.StatusOK
	}
	g.ResponseWriter.WriteHeader(g.status)
	gw := gzipWriterPool.Get().(*gzip.Writer)
	gw.Reset(g.ResponseWriter)
	g.gz = gw
	if g.buf != nil && g.buf.Len() > 0 {
		_, err := gw.Write(g.buf.Bytes())
		g.buf.Reset()
		return err
	}
	return nil
}

func (g *gzipResponseWriter) startPlain() error {
	g.decided = true
	g.compress = false
	if g.status == 0 {
		g.status = http.StatusOK
	}
	g.ResponseWriter.WriteHeader(g.status)
	if g.buf != nil && g.buf.Len() > 0 {
		_, err := g.ResponseWriter.Write(g.buf.Bytes())
		g.buf.Reset()
		return err
	}
	return nil
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		g.status = http.StatusOK
		g.wroteHeader = true
	}
	if !g.decided {
		if !g.eligible() {
			if err := g.startPlain(); err != nil {
				return 0, err
			}
			return g.ResponseWriter.Write(p)
		}
		if g.buf == nil {
			g.buf = jsonBufPool.Get().(*bytes.Buffer)
			g.buf.Reset()
		}
		if g.buf.Len()+len(p) >= gzipMinBytes {
			if err := g.startGzip(); err != nil {
				return 0, err
			}
			return g.gz.Write(p)
		}
		return g.buf.Write(p)
	}
	if g.compress {
		return g.gz.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

func (g *gzipResponseWriter) Flush() {
	if !g.decided {
		_ = g.startPlain()
	}
	if g.gz != nil {
		_ = g.gz.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *gzipResponseWriter) finish() {
	if !g.decided && g.wroteHeader {
		if g.buf != nil && g.buf.Len() > 0 {
			g.Header().Set("Content-Length", strconv.Itoa(g.buf.Len()))
		}
		_ = g.startPlain()
	}
	if g.gz != nil {
		_ = g.gz.Close()
		g.gz.Reset(io.Discard)
		gzipWriterPool.Put(g.gz)
		g.gz = nil
	}
	if g.buf != nil {
		if g.buf.Cap() <= 1<<20 {
			g.buf.Reset()
			jsonBufPool.Put(g.buf)
		}
		g.buf = nil
	}
}

func (s *Server) gzipMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") || isStreamingOrUpgradePath(r) {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipResponseWriter{ResponseWriter: w}
		defer gw.finish()
		next.ServeHTTP(gw, r)
	})
}

func writeJSONResponse(w http.ResponseWriter, status int, v any) {
	buf := jsonBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer func() {
		if buf.Cap() <= 1<<20 {
			buf.Reset()
			jsonBufPool.Put(buf)
		}
	}()
	if err := json.NewEncoder(buf).Encode(v); err != nil {
		return
	}
	if status != 0 {
		w.WriteHeader(status)
	}
	_, _ = w.Write(buf.Bytes())
}

func respond(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		status := 500
		body := map[string]string{"error": err.Error()}
		var e *app.Error
		var sourceError *plugin.TaskSourceError
		var viewActionError *plugin.ViewActionError
		if errors.As(err, &e) {
			status = e.Status
		} else if errors.As(err, &sourceError) {
			status = sourceError.Status
			body["code"] = "task_source_" + sourceError.Code
		} else if errors.As(err, &viewActionError) {
			status = viewActionError.Status
			body["code"] = "view_action_" + viewActionError.Code
		} else if errors.Is(err, provider.ErrAntigravityCLIAuthRequired) {
			status = http.StatusConflict
			body["code"] = "antigravity_cli_auth_required"
		} else if errors.Is(err, app.ErrTaskNoteVersion) {
			status = http.StatusConflict
			body["code"] = "task_note_version"
		} else if errors.Is(err, app.ErrTaskNotesDirectoryChanged) {
			status = http.StatusConflict
			body["code"] = "task_notes_directory_changed"
		} else if errors.Is(err, app.ErrTaskNotesUnavailable) {
			status = http.StatusServiceUnavailable
			if errors.Is(err, os.ErrNotExist) {
				status = http.StatusNotFound
			}
			body["code"] = "task_notes_unavailable"
		} else if errors.Is(err, workspace.ErrFileConflict) {
			status = http.StatusConflict
			body["code"] = "file_conflict"
		} else if errors.Is(err, workspace.ErrCloudOnly) {
			status = http.StatusConflict
			body["code"] = "file_cloud_only"
		} else if errors.Is(err, workspace.ErrDirectory) {
			status = http.StatusBadRequest
			body["code"] = "file_is_directory"
		} else if errors.Is(err, sql.ErrNoRows) || errors.Is(err, os.ErrNotExist) {
			status = 404
		}
		writeJSONResponse(w, status, body)
		return
	}
	writeJSONResponse(w, 0, v)
}

func (s *Server) routes(mux *http.ServeMux) {
	a := s.App
	s.worksRoutes(mux)
	s.sharedConversationRoutes(mux)
	mux.HandleFunc("GET /api/visualizations", func(w http.ResponseWriter, r *http.Request) {
		s.serveChatPreview(w, r, r.URL.Query().Get("run"), "visualization")
	})
	mux.HandleFunc("GET /api/runs/{run}/preview", s.chatPreview)
	mux.HandleFunc("GET /api/shared-conversations/{provider}/{id}/preview", s.chatPreview)
	mux.HandleFunc("GET /api/attachments/{attachment}/preview", s.chatPreview)
	s.pluginRoutes(mux)
	s.mcpServerRoutes(mux)
	s.textGenerationRoutes(mux)
	mux.HandleFunc("GET /api/agents/{id}/terminals", s.listTerminals)
	mux.HandleFunc("GET /api/agents/{id}/terminals/{terminalId}/snapshot", s.terminalSnapshot)
	mux.HandleFunc("GET /api/agents/{id}/terminal", s.terminal)
	mux.HandleFunc("DELETE /api/agents/{id}/terminal", s.closeTerminal)
	mux.HandleFunc("GET /api/agents/{id}/launch-configs", s.launchConfigs)
	mux.HandleFunc("GET /api/ports", s.listPorts)
	mux.HandleFunc("POST /api/ports/{port}/probe", s.probePort)
	mux.HandleFunc("GET /api/ports/{port}/connect", s.connectPort)
	mux.HandleFunc("GET /api/remote/exposed-ports", s.exposedPorts)
	mux.HandleFunc("PUT /api/remote/exposed-ports", s.saveExposedPorts)
	mux.HandleFunc("GET /api/remote-desktop/forward", func(w http.ResponseWriter, r *http.Request) {
		respond(w, s.Remote.SystemForwards(), nil)
	})
	mux.HandleFunc("POST /api/remote-desktop/forward", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Node string `json:"node"`
			Port int    `json:"port"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		info, err := s.Remote.StartSystemForward(input.Node, input.Port)
		respond(w, info, err)
	})
	mux.HandleFunc("DELETE /api/remote-desktop/forward/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.Remote.StopSystemForward(r.PathValue("id"))
		respond(w, true, nil)
	})
	mux.HandleFunc("GET /api/remote-desktop/shell", s.Remote.DesktopShell)
	mux.HandleFunc("GET /api/remote-desktop", func(w http.ResponseWriter, r *http.Request) {
		respond(w, s.Remote.DesktopStatus(r.Context()), nil)
	})
	mux.HandleFunc("PUT /api/remote-desktop", func(w http.ResponseWriter, r *http.Request) {
		var policy remote.DesktopPolicy
		if err := read(w, r, &policy); err != nil {
			respond(w, nil, err)
			return
		}
		if err := s.Remote.SetDesktopPolicy(r.Context(), policy); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, s.Remote.DesktopStatus(r.Context()), nil)
	})
	mux.HandleFunc("POST /api/remote-desktop/stop", func(w http.ResponseWriter, r *http.Request) {
		s.Remote.StopDesktop()
		respond(w, true, nil)
	})
	mux.HandleFunc("GET /api/preview/connect", s.connectPreview)
	s.browserLiveRoutes(mux)
	mux.HandleFunc("GET /api/script/decisions", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.ListScriptDecisions(r.Context(), r.URL.Query().Get("status"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/script/decisions/{id}/answer", func(w http.ResponseWriter, r *http.Request) {
		var in model.ScriptDecisionAnswer
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.AnswerScriptDecision(r.Context(), r.PathValue("id"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/script/decisions/{id}/withdraw", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.WithdrawScriptDecision(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/system/metrics", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, device.CollectSystemMetrics(""), nil)
	})
	mux.HandleFunc("POST /api/nodes/transfer", func(w http.ResponseWriter, r *http.Request) {
		if s.Remote == nil {
			respond(w, nil, &app.Error{Status: 503, Message: "Remote networking is unavailable"})
			return
		}
		var in model.FileTransferRequest
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := s.Remote.TransferFile(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/overview", s.overview)
	mux.HandleFunc("GET /api/providers", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.Providers(r.Context(), r.URL.Query().Get("login") == "true")
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/provider-candidates", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.ProviderCandidates(r.Context())
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/provider-candidates/scan", func(w http.ResponseWriter, r *http.Request) {
		connected, err := a.ConnectLocalProviders(r.Context())
		respond(w, map[string]bool{"connected": connected}, err)
	})
	mux.HandleFunc("POST /api/provider-candidates/{plugin}/{contribution}", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.UseLocalProvider(r.Context(), r.PathValue("plugin"), r.PathValue("contribution"))
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/provider-installs", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, a.ProviderCLIInstalls(), nil)
	})
	mux.HandleFunc("POST /api/provider-installs/{plugin}", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Action string `json:"action"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.InstallProviderCLI(r.Context(), r.PathValue("plugin"), input.Action)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/provider-types", func(w http.ResponseWriter, r *http.Request) { respond(w, provider.Types(), nil) })
	mux.HandleFunc("POST /api/providers", func(w http.ResponseWriter, r *http.Request) {
		var config app.ProviderInput
		if err := read(w, r, &config); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SaveProvider(r.Context(), config)
		respond(w, v, err)
	})
	mux.HandleFunc("DELETE /api/providers/{id}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"deleted": true}, a.DeleteProvider(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("GET /api/providers/{id}/models", func(w http.ResponseWriter, r *http.Request) {
		value, err := a.Catalog(r.Context(), r.PathValue("id"), r.URL.Query().Get("cwd"), r.URL.Query().Get("refresh") == "true")
		respond(w, value, err)
	})
	mux.HandleFunc("PATCH /api/providers/{id}/models/visibility", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Models  []string `json:"models"`
			Visible *bool    `json:"visible"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		if input.Visible == nil {
			respond(w, nil, &app.Error{Status: 400, Message: "Model visibility is required"})
			return
		}
		config, err := a.SetProviderModelVisibility(r.Context(), r.PathValue("id"), input.Models, *input.Visible)
		respond(w, config, err)
	})
	mux.HandleFunc("POST /api/providers/{id}/terminal/{terminal}", s.startProviderTerminal)
	mux.HandleFunc("GET /api/providers/{id}/terminal/{terminal}", s.providerTerminal)
	mux.HandleFunc("DELETE /api/providers/{id}/terminal/{terminal}", s.closeProviderTerminal)
	mux.HandleFunc("GET /api/providers/{id}/usage", func(w http.ResponseWriter, r *http.Request) {
		value, err := a.ProviderUsage(r.Context(), r.PathValue("id"), r.URL.Query().Get("refresh") == "true")
		respond(w, value, err)
	})
	mux.HandleFunc("GET /api/stats/local", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		value, err := a.LocalStats(r.Context(), localstats.Query{
			Period:   q.Get("period"),
			Scope:    q.Get("scope"),
			TimeZone: q.Get("tz"),
			Refresh:  q.Get("refresh") == "true",
		})
		respond(w, value, err)
	})
	mux.HandleFunc("GET /api/stats/local/summary", func(w http.ResponseWriter, r *http.Request) {
		value, err := a.LocalStatsSummary(r.Context(), r.URL.Query().Get("tz"))
		respond(w, value, err)
	})
	mux.HandleFunc("PUT /api/providers/{id}/api-key", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Key *string `json:"key"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		if input.Key == nil {
			respond(w, nil, &app.Error{Status: 400, Message: "Expected an API key"})
			return
		}
		respond(w, map[string]bool{"updated": true}, a.SetProviderAPIKey(r.Context(), r.PathValue("id"), *input.Key))
	})
	mux.HandleFunc("GET /api/providers/{id}/setup", func(w http.ResponseWriter, r *http.Request) {
		value, err := a.ProviderSetup(r.Context(), r.PathValue("id"))
		respond(w, value, err)
	})
	mux.HandleFunc("POST /api/providers/{id}/setup", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Action string `json:"action"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		value, err := a.SetupProvider(r.Context(), r.PathValue("id"), input.Action)
		respond(w, value, err)
	})
	upload := func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, app.MaxAttachmentBytes+(64<<10))
		reader, err := r.MultipartReader()
		if err != nil {
			respond(w, nil, &app.Error{Status: 400, Message: "Expected a file upload"})
			return
		}
		part, err := reader.NextPart()
		if err != nil || part.FormName() != "file" || part.FileName() == "" {
			respond(w, nil, &app.Error{Status: 400, Message: "Expected one file"})
			return
		}
		var file model.Attachment
		if agentID := r.PathValue("agentId"); agentID != "" {
			file, err = a.UploadDraft(r.Context(), agentID, part.FileName(), part)
		} else {
			file, err = a.Upload(r.Context(), r.PathValue("id"), part.FileName(), part)
		}
		if err == nil {
			if _, nextErr := reader.NextPart(); !errors.Is(nextErr, io.EOF) {
				_ = a.DeleteAttachment(r.Context(), file.ID)
				err = &app.Error{Status: 400, Message: "Upload one file at a time"}
			}
		}
		respond(w, file, err)
	}
	mux.HandleFunc("POST /api/chats/{id}/attachments", upload)
	mux.HandleFunc("POST /api/agents/{agentId}/attachments", upload)
	beginUpload := func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		session, err := a.BeginAttachmentUpload(r.Context(), r.PathValue("id"), r.PathValue("agentId"), in.Name, in.Size)
		respond(w, session, err)
	}
	mux.HandleFunc("POST /api/chats/{id}/attachment-uploads", beginUpload)
	mux.HandleFunc("POST /api/agents/{agentId}/attachment-uploads", beginUpload)
	mux.HandleFunc("PUT /api/attachment-uploads/{uploadId}", func(w http.ResponseWriter, r *http.Request) {
		offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
		if err != nil || offset < 0 {
			respond(w, nil, &app.Error{Status: 400, Message: "Valid chunk offset is required"})
			return
		}
		chunk, err := readUploadChunk(w, r)
		if err != nil {
			respond(w, nil, err)
			return
		}
		next, err := a.WriteAttachmentUploadChunk(r.Context(), r.PathValue("uploadId"), offset, chunk)
		if err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, map[string]int64{"offset": next}, nil)
	})
	mux.HandleFunc("POST /api/attachment-uploads/{uploadId}/complete", func(w http.ResponseWriter, r *http.Request) {
		file, err := a.CommitAttachmentUpload(r.Context(), r.PathValue("uploadId"))
		respond(w, file, err)
	})
	mux.HandleFunc("DELETE /api/attachment-uploads/{uploadId}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"deleted": true}, a.AbortAttachmentUpload(r.Context(), r.PathValue("uploadId")))
	})
	mux.HandleFunc("GET /api/attachments/{id}", func(w http.ResponseWriter, r *http.Request) {
		file, err := a.Attachment(r.Context(), r.PathValue("id"))
		if err != nil {
			respond(w, nil, err)
			return
		}
		disposition := "attachment"
		if r.URL.Query().Get("download") != "true" {
			switch file.MediaType {
			case "image/png", "image/jpeg", "image/webp", "image/gif":
				disposition = "inline"
			default:
				if app.IsInlineVideoMediaType(file.MediaType) {
					disposition = "inline"
				}
			}
		}
		w.Header().Set("Content-Type", file.MediaType)
		w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": file.Name}))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		http.ServeFile(w, r, a.AttachmentPath(file))
	})
	mux.HandleFunc("DELETE /api/attachments/{id}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"deleted": true}, a.DeleteAttachment(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/avatars", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, app.MaxAvatarBytes+(64<<10))
		reader, err := r.MultipartReader()
		if err != nil {
			respond(w, nil, &app.Error{Status: 400, Message: "Expected a file upload"})
			return
		}
		part, err := reader.NextPart()
		if err != nil || part.FormName() != "file" || part.FileName() == "" {
			respond(w, nil, &app.Error{Status: 400, Message: "Expected one image"})
			return
		}
		data, err := io.ReadAll(io.LimitReader(part, app.MaxAvatarBytes+1))
		if err != nil || len(data) > app.MaxAvatarBytes {
			respond(w, nil, &app.Error{Status: 400, Message: "Avatar images are limited to 5 MiB"})
			return
		}
		if _, err := reader.NextPart(); !errors.Is(err, io.EOF) {
			respond(w, nil, &app.Error{Status: 400, Message: "Upload one image at a time"})
			return
		}
		avatar, err := a.SaveAvatarImage(data)
		respond(w, avatar, err)
	})
	mux.HandleFunc("GET /api/avatars/{id}", func(w http.ResponseWriter, r *http.Request) {
		file, mediaType, err := a.OpenAvatarImage(r.PathValue("id"))
		if err != nil {
			respond(w, nil, err)
			return
		}
		defer file.Close()
		w.Header().Set("Content-Type", mediaType)
		w.Header().Set("Content-Disposition", "inline")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		http.ServeContent(w, r, "", time.Time{}, file)
	})
	mux.HandleFunc("POST /api/agents", func(w http.ResponseWriter, r *http.Request) {
		var v model.Agent
		if err := read(w, r, &v); err != nil {
			respond(w, nil, err)
			return
		}
		if v.ID != "" {
			respond(w, nil, &app.Error{Status: 400, Message: "Use PUT to edit an agent"})
			return
		}
		v, err := a.SaveAgent(r.Context(), v)
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/agents/{id}", func(w http.ResponseWriter, r *http.Request) {
		var v model.Agent
		if err := read(w, r, &v); err != nil {
			respond(w, nil, err)
			return
		}
		v.ID = r.PathValue("id")
		v, err := a.SaveAgent(r.Context(), v)
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/agents/{id}/selection", func(w http.ResponseWriter, r *http.Request) {
		var sel model.Selection
		if err := read(w, r, &sel); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SaveAgentSelection(r.Context(), r.PathValue("id"), sel)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/agents/{id}/memory", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.AgentMemory(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/agents/{id}/memory", func(w http.ResponseWriter, r *http.Request) {
		var in model.AgentMemoryUpdate
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SaveAgentMemory(r.Context(), r.PathValue("id"), in.Content)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/agents/{id}/memory/suggestions/{suggestionId}", func(w http.ResponseWriter, r *http.Request) {
		var in model.MemorySuggestionAction
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.ResolveAgentMemorySuggestion(r.Context(), r.PathValue("id"), r.PathValue("suggestionId"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/agents/{id}/memory/ignored/remove", func(w http.ResponseWriter, r *http.Request) {
		var in model.MemoryIgnoredRemove
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.RemoveAgentMemoryIgnored(r.Context(), r.PathValue("id"), in.Text)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/agents/{id}/memory/auto-update", func(w http.ResponseWriter, r *http.Request) {
		var in model.MemoryAutoUpdateAction
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.ActOnAgentMemoryAutoUpdate(r.Context(), r.PathValue("id"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/chats", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			AgentID string `json:"agentId"`
			Title   string `json:"title"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.CreateChat(r.Context(), in.AgentID, in.Title)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/search/messages", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		query := q.Get("query")
		agentID := q.Get("agentId")
		chatID := q.Get("chatId")
		kind := q.Get("kind")
		limit, _ := strconv.Atoi(q.Get("limit"))
		beforePos, _ := strconv.ParseInt(q.Get("beforePosition"), 10, 64)
		includeArchived := q.Get("includeArchived") == "true"
		searchRemote := (q.Get("includeNodes") == "true" || q.Get("scope") == "all") && agentID == "" && chatID == "" && s.Remote != nil
		var (
			remoteMatches []model.MessageMatch
			remoteDone    chan struct{}
		)
		if searchRemote {
			remoteDone = make(chan struct{})
			go func() {
				defer close(remoteDone)
				remoteMatches = s.Remote.SearchMessagesAcrossNodes(ctx, query, kind)
			}()
		}
		v, err := a.SearchMessagesWithOptions(ctx, app.MessageSearchOptions{
			Query:           query,
			AgentID:         agentID,
			ChatID:          chatID,
			Kind:            kind,
			Limit:           limit,
			BeforePosition:  beforePos,
			IncludeArchived: includeArchived,
		})
		if remoteDone != nil {
			<-remoteDone
		}
		if err == nil && len(remoteMatches) > 0 {
			v = append(v, remoteMatches...)
			model.SortMessageMatchesNewestFirst(v)
			maxMerged := 60
			if limit > maxMerged {
				maxMerged = limit
			}
			if len(v) > maxMerged {
				v = v[:maxMerged]
			}
		}
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/search/conversation", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		v, err := a.FindConversationMatches(ctx, q.Get("query"), q.Get("chatId"), q.Get("sessionId"))
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/chats/{id}/title", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Title   string `json:"title"`
			TopicID string `json:"topicId,omitempty"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, nil, a.RenameConversation(r.Context(), r.PathValue("id"), in.TopicID, in.Title))
	})
	mux.HandleFunc("GET /api/chats/{id}", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
		limit, _ := strconv.Atoi(q.Get("limit"))
		lazyTools := q.Get("toolOutput") == "lazy"
		lazySteps := q.Get("steps") == "lazy"
		v, err := a.Store.ChatPageWithOptions(r.Context(), r.PathValue("id"), before, limit, store.PageOptions{
			ThroughID:            q.Get("through"),
			After:                afterPosition(r),
			LazyToolOutputs:      lazyTools || lazySteps,
			LazySteps:            lazySteps,
			IncludeTopicPreviews: true,
		})
		applyLazyHistory(v.Runs, v.TopicPreviews, lazyTools, lazySteps)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/agents/{id}/topics", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
		limit, _ := strconv.Atoi(q.Get("limit"))
		lazyTools := q.Get("toolOutput") == "lazy"
		lazySteps := q.Get("steps") == "lazy"
		v, err := a.Store.AgentTopicsPageWithOptions(r.Context(), r.PathValue("id"), before, limit, store.PageOptions{
			ThroughID:            q.Get("through"),
			After:                afterPosition(r),
			LazyToolOutputs:      lazyTools || lazySteps,
			LazySteps:            lazySteps,
			IncludeTopicPreviews: true,
			IncludeMain:          q.Get("includeMain") == "1",
		})
		applyLazyHistory(v.Runs, v.TopicPreviews, lazyTools, lazySteps)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/chats/{id}/delegations", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.Store.ChatDelegations(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/settings/delegation", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.DelegationSettings(r.Context())
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/settings/delegation", func(w http.ResponseWriter, r *http.Request) {
		var in model.DelegationSettings
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SaveDelegationSettings(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/settings/permissions", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.PermissionSettings(r.Context())
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/settings/permissions", func(w http.ResponseWriter, r *http.Request) {
		var in model.PermissionSettings
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SavePermissionSettings(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/settings/questions", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.QuestionSettings(r.Context())
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/settings/questions", func(w http.ResponseWriter, r *http.Request) {
		var in model.QuestionSettings
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SaveQuestionSettings(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/settings/auto-retry", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.AutoRetrySettings(r.Context())
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/settings/auto-retry", func(w http.ResponseWriter, r *http.Request) {
		var in model.AutoRetrySettings
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SaveAutoRetrySettings(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/settings/guardrails", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.GuardrailSettings(r.Context())
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/settings/guardrails", func(w http.ResponseWriter, r *http.Request) {
		var in model.GuardrailSettings
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SaveGuardrailSettings(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/settings/keep-awake", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.KeepAwakeSettings(r.Context())
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/settings/keep-awake", func(w http.ResponseWriter, r *http.Request) {
		var in model.KeepAwakeSettings
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SaveKeepAwakeSettings(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/settings/terminal", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.TerminalSettings(r.Context())
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/settings/terminal", func(w http.ResponseWriter, r *http.Request) {
		var in model.TerminalSettings
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SaveTerminalSettings(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/settings/change-actions", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.ChangeActionSettings(r.Context())
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/settings/change-actions", func(w http.ResponseWriter, r *http.Request) {
		var in model.ChangeActionSettings
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SaveChangeActionSettings(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/settings/secrets", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		v, err := a.SecretProviders(r.Context())
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/settings/secrets", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var in model.SecretProvidersConfig
		if err := readLimit(w, r, &in, 128<<10); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SaveSecretProviders(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/settings/secrets/1password/test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		v, err := a.TestOnePasswordProvider(r.Context())
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/secrets/ephemeral", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var in model.CreateEphemeralSecretInput
		if err := readLimit(w, r, &in, 128<<10); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.CreateEphemeralSecret(r.Context(), in, true)
		respond(w, v, err)
	})
	mux.HandleFunc("DELETE /api/secrets/ephemeral/{secretId}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		respond(w, map[string]bool{"ok": true}, a.RevokeStagedSecret(r.PathValue("secretId")))
	})
	mux.HandleFunc("GET /api/settings/starred-models", func(w http.ResponseWriter, r *http.Request) {
		out := map[string][]string{}
		var raw string
		if err := a.Store.ReadDB().QueryRowContext(r.Context(), "SELECT value FROM settings WHERE key='starred_models'").Scan(&raw); err == nil && raw != "" {
			_ = json.Unmarshal([]byte(raw), &out)
		}
		respond(w, out, nil)
	})
	mux.HandleFunc("PUT /api/settings/starred-models", func(w http.ResponseWriter, r *http.Request) {
		var in map[string][]string
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		cleaned := map[string][]string{}
		for prov, ids := range in {
			if prov == "" || len(cleaned) >= 64 {
				continue
			}
			seen := map[string]bool{}
			list := make([]string, 0, len(ids))
			for _, id := range ids {
				if id != "" && !seen[id] && len(list) < 128 {
					seen[id] = true
					list = append(list, id)
				}
			}
			if len(list) > 0 {
				cleaned[prov] = list
			}
		}
		err := a.Store.Write(r.Context(), func(tx *sql.Tx) error {
			if _, err := tx.Exec("INSERT INTO settings(key,value) VALUES('starred_models',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", store.JSON(cleaned)); err != nil {
				return err
			}
			return store.Event(tx, model.Event{Type: "starred-models"})
		})
		respond(w, cleaned, err)
	})
	mux.HandleFunc("GET /api/delegation/remote-targets", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		v, err := a.RemoteDelegationTargets(ctx, q.Get("chatId"), q.Get("agentId"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/delegations/remote/{id}/answer", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			RequestID string        `json:"requestId"`
			Answer    *model.Answer `json:"answer,omitempty"`
			AllowRun  bool          `json:"allowRun,omitempty"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, map[string]bool{"accepted": true}, a.AnswerRemoteDelegationRequest(r.Context(), r.PathValue("id"), in.RequestID, in.Answer, in.AllowRun))
	})
	mux.HandleFunc("POST /api/delegations/remote/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"accepted": true}, a.StopRemoteDelegation(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/delegations/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"accepted": true}, a.StopDelegation(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("GET /api/chats/{id}/topics", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.Store.ChatTopics(r.Context(), r.PathValue("id"), -1)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/chats/{id}/topics/page", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
		limit, _ := strconv.Atoi(q.Get("limit"))
		page, err := a.Store.ChatTopicsPage(r.Context(), r.PathValue("id"), before, limit)
		respond(w, page, err)
	})
	mux.HandleFunc("POST /api/chats/{id}/topics", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			SourceRunID string `json:"sourceRunId"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.CreateTopicFromRun(r.Context(), r.PathValue("id"), in.SourceRunID)
		respond(w, v, err)
	})
	suggestions := func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		v, err := a.Suggestions(ctx, r.PathValue("id"), r.PathValue("agentId"), q.Get("sessionId"), q.Get("workingCopyId"), q.Get("kind"), q.Get("provider"), q.Get("query"))
		respond(w, v, err)
	}
	mux.HandleFunc("GET /api/chats/{id}/suggestions", suggestions)
	mux.HandleFunc("GET /api/agents/{agentId}/suggestions", suggestions)
	mux.HandleFunc("GET /api/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		lazyTools := q.Get("toolOutput") == "lazy"
		lazySteps := q.Get("steps") == "lazy"
		v, err := a.Store.SessionViewLazy(r.Context(), r.PathValue("id"), lazyTools || lazySteps, lazySteps)
		if v.Root != nil {
			if lazyTools {
				deferRunToolOutput(v.Root)
			}
			if lazySteps {
				v.Root.DeferCompletedSteps()
			}
		}
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/sessions/{id}/runs", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
		limit, _ := strconv.Atoi(q.Get("limit"))
		lazyTools := q.Get("toolOutput") == "lazy"
		lazySteps := q.Get("steps") == "lazy"
		includeSession := q.Get("includeSession") == "1"
		v, err := a.Store.SessionRunPageWithOptions(r.Context(), r.PathValue("id"), before, limit, store.PageOptions{
			ThroughID:       q.Get("through"),
			After:           afterPosition(r),
			LazyToolOutputs: lazyTools || lazySteps,
			LazySteps:       lazySteps,
			IncludeSession:  includeSession,
		})
		if lazyTools {
			deferHistoryToolOutput(v.Runs)
		}
		if lazySteps {
			deferHistorySteps(v.Runs)
		}
		if v.SessionView != nil && v.SessionView.Root != nil {
			if lazyTools {
				deferRunToolOutput(v.SessionView.Root)
			}
			if lazySteps {
				v.SessionView.Root.DeferCompletedSteps()
			}
		}
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/sessions/{id}/inherited-runs", func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		v, err := a.Store.InheritedRuns(r.Context(), r.PathValue("id"), limit)
		if err == nil {
			deferHistoryToolOutput(v.Runs)
			deferHistorySteps(v.Runs)
		}
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/sessions/{id}/fork", func(w http.ResponseWriter, r *http.Request) {
		var in model.ForkSessionInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.ForkSession(r.Context(), r.PathValue("id"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/sessions/{id}/context-reset", func(w http.ResponseWriter, r *http.Request) {
		var in model.ContextResetInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.ResetSessionContext(r.Context(), r.PathValue("id"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/sessions/{id}/context-reset/undo", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ResetID string `json:"resetId,omitempty"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.UndoSessionContextReset(r.Context(), r.PathValue("id"), in.ResetID)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/sessions/read", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Items []model.ReadMark `json:"items"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, map[string]bool{"ok": true}, a.MarkSessionsRead(r.Context(), in.Items))
	})
	mux.HandleFunc("POST /api/sessions/cleared", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Items []model.ClearMark `json:"items"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		res, err := a.MarkSessionsClearedDetailed(r.Context(), in.Items)
		respond(w, map[string]any{"ok": true, "applied": res.Applied, "rejected": res.Rejected}, err)
	})
	mux.HandleFunc("POST /api/sessions/pinned", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Items []model.PinMark `json:"items"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, map[string]bool{"ok": true}, a.MarkSessionsPinned(r.Context(), in.Items))
	})
	mux.HandleFunc("POST /api/sync/mutations", func(w http.ResponseWriter, r *http.Request) {
		var in model.SyncMutationsRequest
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		clientID := strings.TrimSpace(in.ClientID)
		if clientID == "" {
			clientID = "local-desktop"
		}
		v, err := a.ApplySyncMutations(r.Context(), model.SharedScope{}, clientID, in.Mutations, nil)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/desktop/presence", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Active         bool     `json:"active"`
			OpenSessionIDs []string `json:"openSessionIds,omitempty"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		a.SetDesktopPresenceWithSessions(in.Active, in.OpenSessionIDs)
		respond(w, map[string]bool{"active": a.DesktopActive()}, nil)
	})
	mux.HandleFunc("POST /api/messages", func(w http.ResponseWriter, r *http.Request) {
		var in model.SendInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.Send(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/agents/{id}/comparison-info", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.ComparisonScopeInfo(r.Context(), r.PathValue("id"), r.URL.Query().Get("chatId"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/comparisons", func(w http.ResponseWriter, r *http.Request) {
		var in model.ComparisonInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SendComparison(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/comparisons/{id}", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		lazyTools := q.Get("toolOutput") == "lazy"
		lazySteps := q.Get("steps") == "lazy"
		v, err := a.ComparisonResultsLazy(r.Context(), r.PathValue("id"), lazyTools || lazySteps)
		if lazyTools {
			for i := range v {
				deferRunToolOutput(&v[i].Run)
			}
		}
		if lazySteps {
			for i := range v {
				v[i].Run.DeferCompletedSteps()
			}
		}
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/comparisons/{id}/adopt-preflight", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.PreflightAdoptComparison(r.Context(), r.PathValue("id"), r.URL.Query().Get("sessionId"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/comparisons/{id}/adopt", func(w http.ResponseWriter, r *http.Request) {
		var in model.ComparisonAdoptInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.AdoptComparison(r.Context(), r.PathValue("id"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/comparisons/{id}/discard", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.DiscardComparison(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		lazyTools := r.URL.Query().Get("toolOutput") == "lazy"
		run, err := a.Store.ReadRun(r.Context(), r.PathValue("id"), lazyTools)
		if err == nil && lazyTools {
			deferRunToolOutput(&run)
		}
		respond(w, run, err)
	})
	mux.HandleFunc("GET /api/runs/{id}/details/{entry}", func(w http.ResponseWriter, r *http.Request) {
		text, err := a.Store.LookupRunToolOutput(r.Context(), r.PathValue("id"), r.PathValue("entry"))
		respond(w, text, err)
	})
	mux.HandleFunc("POST /api/runs/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"accepted": true}, a.Stop(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/runs/{id}/finish-waiting", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"accepted": true}, a.FinishWaiting(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/runs/{id}/pause", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"accepted": true}, a.Pause(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/runs/{id}/resume", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			NativeTurnID string `json:"nativeTurnId"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, map[string]bool{"accepted": true}, a.Resume(r.Context(), r.PathValue("id"), in.NativeTurnID))
	})
	mux.HandleFunc("POST /api/runs/{id}/retry", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			CommandID string `json:"commandId"`
			Provider  string `json:"provider,omitempty"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.RetryWithProvider(r.Context(), r.PathValue("id"), in.CommandID, in.Provider)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/runs/{id}/cancel-retry", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.CancelAutoRetry(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/runs/{id}/notifications/act", func(w http.ResponseWriter, r *http.Request) {
		var in model.NotificationActInput
		if err := readLimit(w, r, &in, 256<<10); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.ActOnRunNotifications(r.Context(), r.PathValue("id"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/runs/{id}/permission", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Permission string `json:"permission"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, map[string]bool{"applied": true}, a.SetRunPermission(r.Context(), r.PathValue("id"), in.Permission))
	})
	mux.HandleFunc("POST /api/runs/{id}/approvals", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Allow *bool `json:"allow"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		if in.Allow == nil {
			respond(w, nil, &app.Error{Status: 400, Message: "Choose whether to allow approvals for this execution"})
			return
		}
		respond(w, map[string]bool{"applied": true}, a.SetRunApprovals(r.Context(), r.PathValue("id"), *in.Allow))
	})
	mux.HandleFunc("POST /api/runs/{id}/queue", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Action     string `json:"action"`
			SteerRunID string `json:"steerRunId,omitempty"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, map[string]bool{"accepted": true}, a.QueueAction(r.Context(), r.PathValue("id"), in.Action, in.SteerRunID))
	})
	mux.HandleFunc("POST /api/sessions/{id}/queue/resume", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"accepted": true}, a.ResumeQueue(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("PUT /api/sessions/{id}/evidences", func(w http.ResponseWriter, r *http.Request) {
		var in model.SessionEvidenceInput
		if err := readLimit(w, r, &in, 32<<10); err != nil {
			respond(w, nil, err)
			return
		}
		out, err := a.UpsertSessionEvidence(r.Context(), r.PathValue("id"), in, "manual", true)
		respond(w, out, err)
	})
	mux.HandleFunc("DELETE /api/sessions/{id}/evidences", func(w http.ResponseWriter, r *http.Request) {
		out, err := a.RemoveSessionEvidence(r.Context(), r.PathValue("id"), r.URL.Query().Get("key"))
		respond(w, out, err)
	})
	mux.HandleFunc("DELETE /api/sessions/{id}/secrets/{secretId}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		respond(w, map[string]bool{"ok": true}, a.RevokeSessionSecret(r.Context(), r.PathValue("id"), r.PathValue("secretId")))
	})
	mux.HandleFunc("GET /api/pr/alerts", func(w http.ResponseWriter, r *http.Request) {
		out, err := a.ListOpenPRAlerts(r.Context())
		respond(w, out, err)
	})
	mux.HandleFunc("POST /api/pr/alerts/{id}/dismiss", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"ok": true}, a.DismissPRWatchAlert(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("GET /api/sessions/{id}/pr", func(w http.ResponseWriter, r *http.Request) {
		out, err := a.InspectSessionPR(r.Context(), r.PathValue("id"), r.URL.Query().Get("refresh") == "1")
		respond(w, out, err)
	})
	mux.HandleFunc("POST /api/sessions/{id}/pr/watch", func(w http.ResponseWriter, r *http.Request) {
		var in model.BindPRWatchInput
		if err := readOptionalLimit(w, r, &in, 32<<10); err != nil {
			respond(w, nil, err)
			return
		}
		out, err := a.BindSessionPRWatch(r.Context(), r.PathValue("id"), in)
		respond(w, out, err)
	})
	mux.HandleFunc("DELETE /api/sessions/{id}/pr/watch", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"ok": true}, a.UnbindSessionPRWatch(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/sessions/{id}/pr/send-fix", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			AlertID string `json:"alertId,omitempty"`
		}
		if err := readOptionalLimit(w, r, &in, 16<<10); err != nil {
			respond(w, nil, err)
			return
		}
		out, err := a.SendPRFixToSession(r.Context(), r.PathValue("id"), in.AlertID)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /api/sessions/{id}/pr/checks/operate", func(w http.ResponseWriter, r *http.Request) {
		var in model.OperatePRCheckInput
		if err := readLimit(w, r, &in, 16<<10); err != nil {
			respond(w, nil, err)
			return
		}
		out, err := a.OperateSessionPRCheck(r.Context(), r.PathValue("id"), in)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /api/sessions/{id}/delegations/stop", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"accepted": true}, a.StopSessionDelegations(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/sessions/{id}/typing", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Active bool `json:"active"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		a.SetSessionTyping(r.PathValue("id"), in.Active)
		respond(w, map[string]bool{"ok": true}, nil)
	})
	mux.HandleFunc("POST /api/runs/{id}/resolve", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			ConfirmedStopped bool `json:"confirmedStopped"`
		}
		if err := read(w, r, &v); err != nil {
			respond(w, nil, err)
			return
		}
		if !v.ConfirmedStopped {
			respond(w, nil, &app.Error{Status: 400, Message: "Confirm the external execution has stopped first"})
			return
		}
		respond(w, map[string]bool{"resolved": true}, a.Resolve(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/requests/{id}/answer", func(w http.ResponseWriter, r *http.Request) {
		var v model.Answer
		if err := read(w, r, &v); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, map[string]bool{"accepted": true}, a.Answer(r.Context(), r.PathValue("id"), v))
	})
	mux.HandleFunc("POST /api/requests/{id}/cancel-timeout", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"cancelled": true}, a.CancelQuestionTimeout(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/requests/{id}/clarify", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Question string `json:"question"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.ClarifyRequest(r.Context(), r.PathValue("id"), in.Question)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/desktop/prepare-restart", func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		respond(w, map[string]bool{"prepared": true}, a.PrepareDesktopRestart(r.Context()))
	})
	mux.HandleFunc("POST /api/desktop/cancel-restart", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"cancelled": true}, a.CancelDesktopRestart(r.Context()))
	})
	s.workingCopyRoutes(mux, a)
	s.projectRoutes(mux, a)
	s.fileRoutes(mux, "/api/agents/{id}", agentFileScope(a), "", nil)
	s.hostFileRoute(mux, a)
	s.skillRoutes(mux, a)
	mux.HandleFunc("GET /api/agents/{id}/git-roots", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		dirs, release, err := a.UseScope(ctx, r.PathValue("id"), r.URL.Query().Get("sessionId"), "", false)
		if err != nil {
			respond(w, nil, err)
			return
		}
		defer release()
		if len(dirs.Roots) <= 1 {
			roots := make([]model.Root, 0, len(dirs.Roots))
			for _, root := range dirs.Roots {
				if _, err := workspace.CheckoutRoot(ctx, root.Path); err == nil {
					roots = append(roots, root)
				} else if !errors.Is(err, workspace.ErrNotRepository) {
					respond(w, nil, err)
					return
				}
			}
			respond(w, roots, ctx.Err())
			return
		}
		type rootCheck struct {
			keep bool
			err  error
		}
		checks := make([]rootCheck, len(dirs.Roots))
		sem := make(chan struct{}, 6)
		var wg sync.WaitGroup
		for i, root := range dirs.Roots {
			wg.Add(1)
			go func(idx int, item model.Root) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if _, err := workspace.CheckoutRoot(ctx, item.Path); err == nil {
					checks[idx].keep = true
				} else if !errors.Is(err, workspace.ErrNotRepository) {
					checks[idx].err = err
				}
			}(i, root)
		}
		wg.Wait()
		roots := make([]model.Root, 0, len(dirs.Roots))
		for i, check := range checks {
			if check.err != nil {
				respond(w, nil, check.err)
				return
			}
			if check.keep {
				roots = append(roots, dirs.Roots[i])
			}
		}
		respond(w, roots, ctx.Err())
	})
	mux.HandleFunc("GET /api/agents/{id}/git-summary", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		dirs, release, err := a.UseScope(ctx, r.PathValue("id"), r.URL.Query().Get("sessionId"), "", false)
		if err != nil {
			respond(w, nil, err)
			return
		}
		defer release()
		if len(dirs.Roots) <= 1 {
			summaries := make([]model.GitRootSummary, 0, len(dirs.Roots))
			for _, root := range dirs.Roots {
				summary, err := workspace.GitSummary(ctx, root)
				if errors.Is(err, workspace.ErrNotRepository) {
					continue
				}
				if err != nil {
					if ctx.Err() != nil {
						respond(w, nil, ctx.Err())
						return
					}
					summaries = append(summaries, model.GitRootSummary{Root: root, Error: err.Error()})
					continue
				}
				summaries = append(summaries, summary)
			}
			respond(w, summaries, ctx.Err())
			return
		}
		type summaryResult struct {
			summary model.GitRootSummary
			skip    bool
		}
		results := make([]summaryResult, len(dirs.Roots))
		sem := make(chan struct{}, 6)
		var wg sync.WaitGroup
		for i, root := range dirs.Roots {
			wg.Add(1)
			go func(idx int, item model.Root) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				summary, err := workspace.GitSummary(ctx, item)
				if errors.Is(err, workspace.ErrNotRepository) {
					results[idx].skip = true
					return
				}
				if err != nil {
					results[idx].summary = model.GitRootSummary{Root: item, Error: err.Error()}
					return
				}
				results[idx].summary = summary
			}(i, root)
		}
		wg.Wait()
		if ctx.Err() != nil {
			respond(w, nil, ctx.Err())
			return
		}
		summaries := make([]model.GitRootSummary, 0, len(dirs.Roots))
		for _, res := range results {
			if !res.skip {
				summaries = append(summaries, res.summary)
			}
		}
		respond(w, summaries, ctx.Err())
	})
	mux.HandleFunc("GET /api/agents/{id}/diff", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		opts := workspace.DiffOptions{Full: q.Get("full") == "true", IgnoreWhitespace: q.Get("ignoreWhitespace") == "true", Path: q.Get("path")}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if mode := q.Get("mode"); mode == "turn" || mode == "snapshot" {
			review, err := a.RunReview(ctx, r.PathValue("id"), q.Get("sessionId"), q.Get("run"))
			if err != nil {
				respond(w, nil, err)
				return
			}
			v, err := a.ReviewDiff(ctx, review, q.Get("root"), mode == "snapshot", opts)
			respond(w, v, err)
			return
		}
		root, release, err := scope(r, a, r.Method != http.MethodGet)
		if err != nil {
			respond(w, nil, err)
			return
		}
		defer release()
		v, err := workspace.Diff(ctx, root, q.Get("mode"), q.Get("base"), q.Get("head"), opts)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/agents/{id}/changes", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		v, err := a.RunReview(r.Context(), r.PathValue("id"), q.Get("sessionId"), q.Get("run"))
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/agents/{id}/commits", func(w http.ResponseWriter, r *http.Request) {
		root, release, err := scope(r, a, r.Method != http.MethodGet)
		if err != nil {
			respond(w, nil, err)
			return
		}
		defer release()
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		v, err := workspace.RecentCommits(ctx, root)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/agents/{id}/branches", func(w http.ResponseWriter, r *http.Request) {
		root, release, err := scope(r, a, r.Method != http.MethodGet)
		if err != nil {
			respond(w, nil, err)
			return
		}
		defer release()
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		v, err := workspace.Branches(ctx, root)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("GET /api/realtime", func(w http.ResponseWriter, r *http.Request) {
		if s.Realtime == nil {
			http.Error(w, "realtime unavailable", http.StatusServiceUnavailable)
			return
		}
		s.Realtime.ServeClient(w, r, "local")
	})
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	id := s.App.Store.DeviceID
	options := eventstream.StreamOptions(r.URL.Query())
	view := eventstream.View{Project: func(e *model.Event) {
		e.NodeID = id
		if options.Lazy && e.Run != nil {
			run := *e.Run
			deferRunToolOutput(&run)
			e.Run = &run
		}
	}}
	eventstream.Serve(w, r, s.App.Store, nil, view)
}

func readUploadChunk(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	ct := strings.ToLower(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]))
	var chunk []byte
	var err error
	if ct == "application/json" {
		var in struct {
			Data string `json:"data"`
		}
		if err = json.NewDecoder(http.MaxBytesReader(w, r.Body, int64(app.AttachmentUploadChunkBytes)*4/3+4096)).Decode(&in); err != nil {
			return nil, &app.Error{Status: 400, Message: "Invalid chunk payload"}
		}
		chunk, err = base64.StdEncoding.DecodeString(in.Data)
		if err != nil {
			return nil, &app.Error{Status: 400, Message: "Invalid base64 chunk data"}
		}
	} else {
		chunk, err = io.ReadAll(io.LimitReader(r.Body, int64(app.AttachmentUploadChunkBytes)+1))
		if err != nil {
			return nil, &app.Error{Status: 400, Message: "Could not read chunk body"}
		}
	}
	if len(chunk) > app.AttachmentUploadChunkBytes {
		return nil, &app.Error{Status: 413, Message: "Chunk exceeds 1 MiB limit"}
	}
	return chunk, nil
}
