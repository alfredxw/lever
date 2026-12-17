package httpapi

import (
	"context"
	_ "embed"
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

const (
	maxPluginViewSessions = 512
	maxHTMLPreviewSessions = 512
	htmlPreviewSessionTTL  = 4 * time.Hour
)

type htmlPreviewSession struct {
	rootDir       string
	singleFile    string
	hostCheck     bool
	visualization bool
	nodeID        string
	peerPrefix    string
	parentOrigin  string
	lastUsed      time.Time
}

type pluginViewSessionEntry struct {
	installID    string
	viewID       string
	revision     int64
	nonce        string
	parentOrigin string
	createdAt    time.Time
}

type pluginViewServer struct {
	listener       net.Listener
	unregisterPort func()
	http           *http.Server
	origin   string
	host     string
	mu       sync.Mutex
	sessions map[string]pluginViewSessionEntry
	previews map[string]*htmlPreviewSession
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
	l, err := net.Listen("tcp", net.JoinHostPort(loopbackHost, "0"))
	if err != nil {
		return err
	}
	pv := &pluginViewServer{
		listener:       l,
		unregisterPort: device.RegisterInternalAddr(l.Addr()),
		origin:         "http://" + l.Addr().String(),
		host:     l.Addr().String(),
		sessions: make(map[string]pluginViewSessionEntry),
		previews: make(map[string]*htmlPreviewSession),
	}
	pv.http = &http.Server{
		Handler:           s.pluginViewHandler(pv),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
	s.pluginViews = pv
	return nil
}

func (s *Server) pluginViewsOrigin() string {
	if s.pluginViews == nil {
		return ""
	}
	return s.pluginViews.origin
}

func (s *Server) revokePluginViews(installID string) {
	if s.pluginViews == nil || installID == "" {
		return
	}
	s.pluginViews.mu.Lock()
	defer s.pluginViews.mu.Unlock()
	for token, entry := range s.pluginViews.sessions {
		if entry.installID == installID {
			delete(s.pluginViews.sessions, token)
		}
	}
}

func (s *Server) closePluginViews(ctx context.Context) error {
	if s.pluginViews == nil {
		return nil
	}
	err := s.pluginViews.http.Shutdown(ctx)
	if closeErr := s.pluginViews.listener.Close(); closeErr != nil && !isNetClosed(closeErr) {
		if err == nil {
			err = closeErr
		}
	}
	if s.pluginViews.unregisterPort != nil {
		s.pluginViews.unregisterPort()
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
	parentOrigin := s.URL
	if reqOrigin := r.Header.Get("Origin"); reqOrigin != "" && s.allowsOrigin(reqOrigin) {
		parentOrigin = reqOrigin
	}
	token := strings.ReplaceAll(app.ID()+app.ID(), "-", "")
	nonce := strings.ReplaceAll(app.ID(), "-", "")

	s.pluginViews.mu.Lock()
	if len(s.pluginViews.sessions) >= maxPluginViewSessions {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range s.pluginViews.sessions {
			if oldestKey == "" || v.createdAt.Before(oldestTime) {
				oldestKey, oldestTime = k, v.createdAt
			}
		}
		if oldestKey != "" {
			delete(s.pluginViews.sessions, oldestKey)
		}
	}
	s.pluginViews.sessions[token] = pluginViewSessionEntry{
		installID:    p.ID,
		viewID:       view.ID,
		revision:     p.Revision,
		nonce:        nonce,
		parentOrigin: parentOrigin,
		createdAt:    time.Now(),
	}
	s.pluginViews.mu.Unlock()

	viewURL := s.pluginViews.origin + "/v/" + token + "/" + url.PathEscape(entryFile) +
		"?__lever_nonce=" + url.QueryEscape(nonce) +
		"&__lever_parent=" + url.QueryEscape(parentOrigin)

	respond(w, model.PluginViewSession{
		URL:          viewURL,
		Origin:       s.pluginViews.origin,
		Token:        token,
		Nonce:        nonce,
		ParentOrigin: parentOrigin,
	}, nil)
}

func (s *Server) pluginViewHandler(pv *pluginViewServer) http.Handler {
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
		s.servePluginViewAsset(w, r, pv)
	})
	mux.HandleFunc("GET /p/{token}/{asset...}", func(w http.ResponseWriter, r *http.Request) {
		s.serveIsolatedHTMLPreview(w, r, pv)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != pv.host {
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

func (s *Server) servePluginViewAsset(w http.ResponseWriter, r *http.Request, pv *pluginViewServer) {
	token := r.PathValue("token")
	pv.mu.Lock()
	sess, ok := pv.sessions[token]
	pv.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	p, view, err := s.App.PluginView(r.Context(), sess.installID, sess.viewID)
	if err != nil || p.Revision != sess.revision {
		pv.mu.Lock()
		delete(pv.sessions, token)
		pv.mu.Unlock()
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

	isHTML := ext == ".html" || ext == ".htm"
	setPluginViewHeaders(w, r, mediaType, isHTML, s.frameAncestors(sess.parentOrigin), view.ConnectOrigins)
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

func setPluginViewHeaders(w http.ResponseWriter, r *http.Request, mediaType string, isHTML bool, frameAncestors string, connectOrigins []string) {
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	if isHTML {
		if dest := r.Header.Get("Sec-Fetch-Dest"); dest != "" && dest != "iframe" {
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
