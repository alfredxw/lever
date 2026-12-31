package httpapi

import (
	"context"
	_ "embed"
	"errors"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"lever/internal/app"
	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/plugin"
	"lever/internal/workspace"
)

//go:embed plugin_view_bridge.js
var pluginViewBridgeJS []byte

//go:embed plugin_view_theme.css
var pluginViewThemeCSS []byte

const maxPluginViewSessions = 512

type pluginViewSessionEntry struct {
	installID    string
	viewID       string
	revision     int64
	nonce        string
	parentOrigin string
	createdAt    time.Time
}

type pluginOriginServer struct {
	installID      string
	listener       net.Listener
	unregisterPort func()
	http           *http.Server
	origin         string
	host           string
	mu             sync.Mutex
	sessions       map[string]pluginViewSessionEntry
	closeOnce      sync.Once
}

func (srv *pluginOriginServer) close(ctx context.Context) error {
	var err error
	srv.closeOnce.Do(func() {
		err = srv.http.Shutdown(ctx)
		if err != nil {
			_ = srv.http.Close()
		}
		if closeErr := srv.listener.Close(); closeErr != nil && !isNetClosed(closeErr) {
			if err == nil {
				err = closeErr
			}
		}
		if srv.unregisterPort != nil {
			srv.unregisterPort()
		}
	})
	return err
}

type pluginViewManager struct {
	loopbackHost string
	mu           sync.Mutex
	closed       bool
	origins      map[string]*pluginOriginServer
}

var pluginViewAssetTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".htm":  "text/html; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".mjs":  "text/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".json": "application/json; charset=utf-8",
	".wasm": "application/wasm",
	".txt":  "text/plain; charset=utf-8",
	".md":   "text/markdown; charset=utf-8",
	".map":  "application/json; charset=utf-8",
}

func (s *Server) initPluginViews(loopbackHost string) error {
	s.pluginViews = &pluginViewManager{
		loopbackHost: loopbackHost,
		origins:      make(map[string]*pluginOriginServer),
	}
	return nil
}

func (s *Server) isolatedFrameSrc() string {
	if s.pluginViews != nil && s.pluginViews.loopbackHost != "" {
		return "http://" + net.JoinHostPort(s.pluginViews.loopbackHost, "*")
	}
	if s.htmlPreviews != nil && s.htmlPreviews.origin != "" {
		return s.htmlPreviews.origin
	}
	return ""
}

func (s *Server) pluginOriginFor(installID string) (*pluginOriginServer, error) {
	mgr := s.pluginViews
	if mgr == nil {
		return nil, errors.New("plugin views server is not available")
	}
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	if mgr.closed {
		return nil, errors.New("plugin views server is closed")
	}
	if srv, ok := mgr.origins[installID]; ok {
		return srv, nil
	}
	l, err := net.Listen("tcp", net.JoinHostPort(mgr.loopbackHost, "0"))
	if err != nil {
		return nil, err
	}
	srv := &pluginOriginServer{
		installID:      installID,
		listener:       l,
		unregisterPort: device.RegisterInternalAddr(l.Addr()),
		origin:         "http://" + l.Addr().String(),
		host:           l.Addr().String(),
		sessions:       make(map[string]pluginViewSessionEntry),
	}
	srv.http = &http.Server{
		Handler:           s.pluginViewHandler(srv),
		BaseContext:       func(net.Listener) context.Context { return s.baseContext() },
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
	mgr.origins[installID] = srv
	go func() {
		_ = srv.http.Serve(l)
	}()
	return srv, nil
}

func (s *Server) revokePluginViews(installID string) {
	if s.pluginViews == nil || installID == "" {
		return
	}
	s.pluginViews.mu.Lock()
	srv := s.pluginViews.origins[installID]
	s.pluginViews.mu.Unlock()
	if srv == nil {
		return
	}
	srv.mu.Lock()
	clear(srv.sessions)
	srv.mu.Unlock()
}

func (s *Server) closePluginViewOrigin(installID string) {
	mgr := s.pluginViews
	if mgr == nil || installID == "" {
		return
	}
	mgr.mu.Lock()
	srv := mgr.origins[installID]
	delete(mgr.origins, installID)
	mgr.mu.Unlock()
	if srv == nil {
		return
	}
	srv.mu.Lock()
	clear(srv.sessions)
	srv.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.close(ctx)
}

func (s *Server) closePluginViews(ctx context.Context) error {
	if s.pluginViews == nil {
		return nil
	}
	s.pluginViews.mu.Lock()
	s.pluginViews.closed = true
	servers := make([]*pluginOriginServer, 0, len(s.pluginViews.origins))
	for id, srv := range s.pluginViews.origins {
		servers = append(servers, srv)
		delete(s.pluginViews.origins, id)
	}
	s.pluginViews.mu.Unlock()

	var err error
	for _, srv := range servers {
		if closeErr := srv.close(ctx); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}
	return err
}

func isNetClosed(err error) bool {
	return err == net.ErrClosed || strings.Contains(err.Error(), "use of closed network connection")
}

func (s *Server) createPluginViewSession(w http.ResponseWriter, r *http.Request) {
	if s.pluginViews == nil {
		respond(w, nil, &app.Error{Status: http.StatusServiceUnavailable, Message: "Plugin views server is not available"})
		return
	}
	installID := r.PathValue("id")
	viewID := r.PathValue("viewId")
	p, view, err := s.App.PluginView(r.Context(), installID, viewID)
	if err != nil {
		respond(w, nil, err)
		return
	}
	_, entryFile, err := plugin.ViewStaticRoot(p.Directory, view.Entry)
	if err != nil {
		respond(w, nil, &app.Error{Status: http.StatusBadGateway, Message: err.Error()})
		return
	}
	srv, err := s.pluginOriginFor(p.ID)
	if err != nil {
		respond(w, nil, &app.Error{Status: http.StatusServiceUnavailable, Message: "Plugin views server is not available"})
		return
	}
	parentOrigin := s.URL
	if reqOrigin := r.Header.Get("Origin"); reqOrigin != "" && s.allowsOrigin(reqOrigin) {
		parentOrigin = reqOrigin
	}
	token := strings.ReplaceAll(app.ID()+app.ID(), "-", "")
	nonce := strings.ReplaceAll(app.ID(), "-", "")

	srv.mu.Lock()
	if len(srv.sessions) >= maxPluginViewSessions {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range srv.sessions {
			if oldestKey == "" || v.createdAt.Before(oldestTime) {
				oldestKey, oldestTime = k, v.createdAt
			}
		}
		if oldestKey != "" {
			delete(srv.sessions, oldestKey)
		}
	}
	srv.sessions[token] = pluginViewSessionEntry{
		installID:    p.ID,
		viewID:       view.ID,
		revision:     p.Revision,
		nonce:        nonce,
		parentOrigin: parentOrigin,
		createdAt:    time.Now(),
	}
	srv.mu.Unlock()

	viewURL := srv.origin + "/v/" + token + "/" + url.PathEscape(entryFile) +
		"?__lever_nonce=" + url.QueryEscape(nonce) +
		"&__lever_parent=" + url.QueryEscape(parentOrigin)

	respond(w, model.PluginViewSession{
		URL:          viewURL,
		Origin:       srv.origin,
		Token:        token,
		Nonce:        nonce,
		ParentOrigin: parentOrigin,
	}, nil)
}

func (s *Server) pluginViewHandler(srv *pluginOriginServer) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /__lever/bridge.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(pluginViewBridgeJS)
	})
	mux.HandleFunc("GET /__lever/theme.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(pluginViewThemeCSS)
	})
	mux.HandleFunc("GET /v/{token}/{asset...}", func(w http.ResponseWriter, r *http.Request) {
		s.servePluginViewAsset(w, r, srv)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != srv.host {
			http.Error(w, "Unexpected host", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) servePluginViewAsset(w http.ResponseWriter, r *http.Request, srv *pluginOriginServer) {
	token := r.PathValue("token")
	srv.mu.Lock()
	sess, ok := srv.sessions[token]
	srv.mu.Unlock()
	if !ok || sess.installID != srv.installID {
		http.NotFound(w, r)
		return
	}
	p, view, err := s.App.PluginView(r.Context(), sess.installID, sess.viewID)
	if err != nil || p.Revision != sess.revision {
		srv.mu.Lock()
		delete(srv.sessions, token)
		srv.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	root, entryFile, err := plugin.ViewStaticRoot(p.Directory, view.Entry)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	asset := strings.TrimPrefix(r.PathValue("asset"), "/")
	if asset == "" {
		asset = entryFile
	}
	if !isSafeViewAssetPath(asset) {
		http.NotFound(w, r)
		return
	}
	file, mediaType, err := workspace.OpenAsset(root, asset)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()

	ext := strings.ToLower(filepath.Ext(asset))
	if explicit := pluginViewAssetTypes[ext]; explicit != "" {
		mediaType = explicit
	}

	setPluginViewHeaders(w, r, mediaType, s.frameAncestors(sess.parentOrigin), view.ConnectOrigins)
	http.ServeContent(w, r, "", time.Time{}, file)
}

func (s *Server) frameAncestors(parentOrigin string) string {
	ancestors := []string{s.URL}
	if renderer := s.renderer.Load(); renderer != nil && renderer.origin != "" && renderer.origin != s.URL {
		ancestors = append(ancestors, renderer.origin)
	}
	if parentOrigin != "" && parentOrigin != s.URL {
		present := false
		for _, item := range ancestors {
			if item == parentOrigin {
				present = true
				break
			}
		}
		if !present {
			ancestors = append(ancestors, parentOrigin)
		}
	}
	return strings.Join(ancestors, " ")
}

func isActivePluginViewDocument(mediaType string) bool {
	mt := strings.ToLower(strings.TrimSpace(strings.Split(mediaType, ";")[0]))
	switch mt {
	case "text/html", "image/svg+xml", "application/xhtml+xml", "application/xml", "text/xml":
		return true
	default:
		return false
	}
}

func setPluginViewHeaders(w http.ResponseWriter, r *http.Request, mediaType string, frameAncestors string, connectOrigins []string) {
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	if isActivePluginViewDocument(mediaType) {
		if dest := r.Header.Get("Sec-Fetch-Dest"); dest != "" && dest != "iframe" {
			if dest == "image" && strings.HasPrefix(strings.ToLower(mediaType), "image/svg+xml") {
				w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; frame-ancestors "+frameAncestors)
				return
			}
			w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors "+frameAncestors)
			return
		}
	}
	connectSrc := "'self'"
	if len(connectOrigins) > 0 {
		connectSrc += " " + strings.Join(connectOrigins, " ")
	}
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; "+
			"script-src 'self' 'unsafe-inline' 'wasm-unsafe-eval'; "+
			"style-src 'self' 'unsafe-inline'; "+
			"img-src 'self' data: blob: https:; "+
			"font-src 'self' data:; "+
			"media-src 'self' data: blob:; "+
			"connect-src "+connectSrc+"; "+
			"base-uri 'self'; "+
			"form-action 'none'; "+
			"frame-ancestors "+frameAncestors)
}

func isSafeViewAssetPath(asset string) bool {
	if asset == "" || strings.ContainsAny(asset, "\\\x00") {
		return false
	}
	for _, seg := range strings.Split(asset, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return false
		}
		if strings.EqualFold(seg, plugin.ManifestFile) {
			return false
		}
	}
	return true
}
