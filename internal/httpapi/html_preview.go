package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"lever/internal/app"
	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/remoteproto"
	"lever/internal/store"
	"lever/internal/workspace"
)

const (
	maxHTMLPreviewSessions    = 512
	htmlPreviewSessionTTL     = 4 * time.Hour
	maxLocalPreviewInjectBytes = 16 << 20
)

type htmlPreviewSession struct {
	rootDir       string
	singleFile    string
	hostCheck     bool
	broadHostDir  bool
	visualization bool
	nodeID        string
	peerPrefix    string
	parentOrigin  string
	lastUsed      time.Time
}

type htmlPreviewServer struct {
	listener       net.Listener
	unregisterPort func()
	http           *http.Server
	origin         string
	host           string
	mu             sync.Mutex
	previews       map[string]*htmlPreviewSession
	closeOnce      sync.Once
}

func (s *Server) initHTMLPreviews(loopbackHost string) error {
	l, err := net.Listen("tcp", net.JoinHostPort(loopbackHost, "0"))
	if err != nil {
		return err
	}
	hp := &htmlPreviewServer{
		listener:       l,
		unregisterPort: device.RegisterInternalAddr(l.Addr()),
		origin:         "http://" + l.Addr().String(),
		host:           l.Addr().String(),
		previews:       make(map[string]*htmlPreviewSession),
	}
	hp.http = &http.Server{
		Handler:           s.htmlPreviewHandler(hp),
		BaseContext:       func(net.Listener) context.Context { return s.baseContext() },
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
	s.htmlPreviews = hp
	return nil
}

func (s *Server) closeHTMLPreviews(ctx context.Context) error {
	hp := s.htmlPreviews
	if hp == nil {
		return nil
	}
	var err error
	hp.closeOnce.Do(func() {
		err = hp.http.Shutdown(ctx)
		if err != nil {
			_ = hp.http.Close()
		}
		if closeErr := hp.listener.Close(); closeErr != nil && !isNetClosed(closeErr) {
			if err == nil {
				err = closeErr
			}
		}
		if hp.unregisterPort != nil {
			hp.unregisterPort()
		}
	})
	return err
}

func (s *Server) htmlPreviewHandler(hp *htmlPreviewServer) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /p/{token}/{asset...}", func(w http.ResponseWriter, r *http.Request) {
		s.serveIsolatedHTMLPreview(w, r, hp)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != hp.host {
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

func isHTMLAssetPath(name string) bool {
	ext := filepath.Ext(name)
	return strings.EqualFold(ext, ".html") || strings.EqualFold(ext, ".htm")
}

func isBlockedPreviewRelPath(rel string) bool {
	if strings.ContainsRune(rel, 0) {
		return true
	}
	normalized := strings.ReplaceAll(rel, "\\", "/")
	trimmed := strings.TrimPrefix(normalized, "/")
	if trimmed == "" || trimmed == "." {
		return false
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "" || cleaned == "." {
		return false
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") || !filepath.IsLocal(filepath.FromSlash(cleaned)) {
		return true
	}
	return workspace.IsSensitiveRelPath(cleaned)
}

func isBlockedLocalPreviewAsset(root, rel string) bool {
	if isBlockedPreviewRelPath(rel) {
		return true
	}
	absPath := filepath.Join(root, filepath.FromSlash(rel))
	if canonical, err := filepath.EvalSymlinks(absPath); err == nil {
		if workspace.IsSensitiveEnvFile(filepath.Base(canonical)) || workspace.IsSensitiveCredentialFile(filepath.Base(canonical)) {
			return true
		}
		rootCanonical, rErr := filepath.EvalSymlinks(root)
		if rErr != nil {
			return true
		}
		canonRel, relErr := filepath.Rel(rootCanonical, canonical)
		if relErr != nil || !filepath.IsLocal(canonRel) {
			return true
		}
		if canonRel != "." && isBlockedPreviewRelPath(filepath.ToSlash(canonRel)) {
			return true
		}
	}
	return false
}

var (
	previewHomeClaudeSecretFiles = []string{".claude.json", ".claude-custom-oauth.json"}
	previewClaudeSecretFiles     = []string{".credentials.json", "settings.json", "settings.local.json"}
	previewCodexSecretFiles      = []string{"auth.json"}
	previewAntigravitySecretFile = []string{"antigravity-oauth-token", "settings.json"}
)

func (s *Server) isBlockedHostAgentCredential(ctx context.Context, canonical string) bool {
	base := strings.ToLower(filepath.Base(canonical))
	isHomeClaude := slices.Contains(previewHomeClaudeSecretFiles, base)
	isClaude := slices.Contains(previewClaudeSecretFiles, base)
	isCodex := slices.Contains(previewCodexSecretFiles, base)
	isAntigravity := slices.Contains(previewAntigravitySecretFile, base)
	if !isHomeClaude && !isClaude && !isCodex && !isAntigravity {
		return false
	}
	foldDir := func(dir string) string {
		return strings.ToLower(filepath.ToSlash(filepath.Clean(dir)))
	}
	matchesDir := func(targetFolded string, candidates []string) bool {
		for _, candidate := range candidates {
			if foldDir(candidate) == targetFolded {
				return true
			}
			if resolved, err := filepath.EvalSymlinks(candidate); err == nil && foldDir(resolved) == targetFolded {
				return true
			}
		}
		return false
	}
	dir := foldDir(filepath.Dir(canonical))
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		home = ""
	}
	if isHomeClaude && home != "" && matchesDir(dir, []string{home}) {
		return true
	}
	var claudeDirs, codexDirs, agyDirs []string
	add := func(list *[]string, raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if raw == "~" || strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
			if home == "" {
				return
			}
			if raw == "~" {
				raw = home
			} else {
				raw = filepath.Join(home, filepath.FromSlash(strings.ReplaceAll(raw[2:], "\\", "/")))
			}
		} else {
			raw = filepath.FromSlash(raw)
		}
		if !filepath.IsAbs(raw) {
			return
		}
		cleaned := filepath.Clean(raw)
		if !slices.Contains(*list, cleaned) {
			*list = append(*list, cleaned)
		}
	}
	addGemini := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		add(&agyDirs, filepath.Join(raw, "antigravity-cli"))
		add(&agyDirs, filepath.Join(raw, "antigravity-acp"))
	}
	if home != "" {
		add(&claudeDirs, filepath.Join(home, ".claude"))
		add(&codexDirs, filepath.Join(home, ".codex"))
		addGemini(filepath.Join(home, ".gemini"))
	}
	add(&claudeDirs, os.Getenv("CLAUDE_CONFIG_DIR"))
	add(&codexDirs, os.Getenv("CODEX_HOME"))
	add(&agyDirs, os.Getenv("ANTIGRAVITY_CLI_CONFIG_DIR"))
	addGemini(os.Getenv("GEMINI_HOME"))
	if s.App != nil && s.App.Store != nil && s.App.Store.ReadDB() != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		providers, perr := store.List[model.Provider](ctx, s.App.Store.ReadDB(), "SELECT data FROM providers")
		if perr != nil {
			return true
		}
		for _, cfg := range providers {
			switch cfg.Type {
			case "claude":
				add(&claudeDirs, cfg.ConfigDir)
				add(&claudeDirs, cfg.Env["CLAUDE_CONFIG_DIR"])
			case "codex":
				add(&codexDirs, cfg.ConfigDir)
				add(&codexDirs, cfg.Env["CODEX_HOME"])
			case "antigravity":
				add(&agyDirs, cfg.ConfigDir)
				addGemini(cfg.ConfigDir)
				add(&agyDirs, cfg.Env["ANTIGRAVITY_CLI_CONFIG_DIR"])
				addGemini(cfg.Env["GEMINI_HOME"])
			}
		}
	}
	return (isClaude && matchesDir(dir, claudeDirs)) ||
		(isCodex && matchesDir(dir, codexDirs)) ||
		(isAntigravity && matchesDir(dir, agyDirs))
}

func escapePreviewAssetPath(rel string) string {
	clean := path.Clean(strings.ReplaceAll(rel, "\\", "/"))
	clean = strings.TrimPrefix(clean, "/")
	if clean == "" || clean == "." {
		return ""
	}
	parts := strings.Split(clean, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

// redirectPreviewLocation writes a Location header verbatim (unlike
// http.Redirect, which rewrites relative locations to /...).
func redirectPreviewLocation(w http.ResponseWriter, location string) {
	w.Header().Set("Location", location)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusFound)
}

func writePreviewUnavailable(w http.ResponseWriter, r *http.Request, asset string, status int) {
	dest := r.Header.Get("Sec-Fetch-Dest")
	if isHTMLAssetPath(asset) || dest == "iframe" || dest == "document" || strings.Contains(r.Header.Get("Accept"), "text/html") {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `<p role="alert">HTML preview is unavailable.</p>`)
		return
	}
	http.Error(w, http.StatusText(status), status)
}

func newPreviewToken() string {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return base64.RawURLEncoding.EncodeToString(raw[:])
	}
	return strings.ReplaceAll(app.ID()+app.ID(), "-", "")
}

func (s *Server) issueHTMLPreviewURL(r *http.Request, entry htmlPreviewSession, escapedAsset string) (string, bool) {
	hp := s.htmlPreviews
	if hp == nil {
		return "", false
	}
	parentOrigin := s.URL
	if reqOrigin := r.Header.Get("Origin"); reqOrigin != "" && s.allowsOrigin(reqOrigin) {
		parentOrigin = reqOrigin
	}
	now := time.Now()
	entry.parentOrigin = parentOrigin
	entry.lastUsed = now

	token := newPreviewToken()
	hp.mu.Lock()
	for k, existing := range hp.previews {
		if now.Sub(existing.lastUsed) > htmlPreviewSessionTTL {
			delete(hp.previews, k)
		}
	}
	if len(hp.previews) >= maxHTMLPreviewSessions {
		var oldestKey string
		var oldestTime time.Time
		for k, existing := range hp.previews {
			if oldestKey == "" || existing.lastUsed.Before(oldestTime) {
				oldestKey, oldestTime = k, existing.lastUsed
			}
		}
		if oldestKey != "" {
			delete(hp.previews, oldestKey)
		}
	}
	stored := entry
	hp.previews[token] = &stored
	hp.mu.Unlock()

	return hp.origin + "/p/" + token + "/" + escapedAsset, true
}

func (s *Server) serveIsolatedHTMLPreview(w http.ResponseWriter, r *http.Request, hp *htmlPreviewServer) {
	token := r.PathValue("token")
	asset := r.PathValue("asset")
	now := time.Now()

	hp.mu.Lock()
	sess, ok := hp.previews[token]
	var entry htmlPreviewSession
	if ok {
		if now.Sub(sess.lastUsed) > htmlPreviewSessionTTL {
			delete(hp.previews, token)
			ok = false
		} else {
			sess.lastUsed = now
			entry = *sess
		}
	}
	hp.mu.Unlock()
	if !ok {
		writePreviewUnavailable(w, r, asset, http.StatusNotFound)
		return
	}

	cfg := remoteproto.IsolatedPreviewConfig{
		IsolatedOrigin: true,
		FrameAncestors: s.frameAncestors(entry.parentOrigin),
	}

	if entry.nodeID != "" {
		if s.Remote == nil {
			writePreviewUnavailable(w, r, asset, http.StatusServiceUnavailable)
			return
		}
		s.Remote.ServeIsolatedNodePreview(w, r, entry.nodeID, entry.peerPrefix+asset, cfg)
		return
	}

	if entry.singleFile != "" {
		clean := strings.TrimPrefix(strings.ReplaceAll(asset, "\\", "/"), "/")
		if clean != entry.singleFile {
			writePreviewUnavailable(w, r, asset, http.StatusNotFound)
			return
		}
		if entry.hostCheck {
			s.serveIsolatedHostPreviewAsset(w, r, entry.rootDir, entry.singleFile, false, cfg)
			return
		}
		serveIsolatedLocalPreviewAsset(w, r, entry.rootDir, entry.singleFile, false, cfg)
		return
	}

	if entry.hostCheck {
		s.serveIsolatedHostPreviewAsset(w, r, entry.rootDir, asset, entry.broadHostDir, cfg)
		return
	}

	serveIsolatedLocalPreviewAsset(w, r, entry.rootDir, asset, entry.visualization, cfg)
}

var broadHostPreviewWebAssetExts = map[string]struct{}{
	".html": {}, ".htm": {},
	".css": {}, ".js": {}, ".mjs": {}, ".cjs": {},
	".json": {}, ".map": {}, ".webmanifest": {}, ".wasm": {},
	".svg": {}, ".png": {}, ".jpg": {}, ".jpeg": {}, ".gif": {}, ".webp": {}, ".avif": {}, ".bmp": {}, ".ico": {},
	".woff": {}, ".woff2": {}, ".ttf": {}, ".otf": {}, ".eot": {},
	".mp3": {}, ".mp4": {}, ".webm": {}, ".wav": {}, ".ogg": {}, ".m4a": {}, ".oga": {}, ".ogv": {}, ".m4v": {}, ".aac": {}, ".flac": {}, ".opus": {},
	".glsl": {}, ".vert": {}, ".frag": {}, ".obj": {}, ".mtl": {}, ".glb": {}, ".gltf": {},
}

// isBroadHostPreviewAssetAllowed restricts sibling subresource reads when an
// HTML file lives directly in $HOME or a filesystem root: dotfiles/dotdirs and
// non-web personal documents (like .txt/.pdf/.sqlite) stay blocked while normal
// sibling HTML/CSS/JS/image/font/media/JSON prototype assets still load.
func isBroadHostPreviewAssetAllowed(rel string, isDir bool) bool {
	cleaned := path.Clean(strings.TrimPrefix(strings.ReplaceAll(rel, "\\", "/"), "/"))
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return false
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == "" || seg == "." || strings.HasPrefix(seg, ".") {
			return false
		}
	}
	if isDir {
		return true
	}
	_, ok := broadHostPreviewWebAssetExts[strings.ToLower(path.Ext(cleaned))]
	return ok
}

func (s *Server) resolveHostPreviewAsset(ctx context.Context, hostDir, asset string, broadHostDir bool) (string, bool) {
	if isBlockedPreviewRelPath(asset) {
		return "", false
	}
	if broadHostDir {
		for _, seg := range strings.Split(strings.TrimPrefix(strings.ReplaceAll(asset, "\\", "/"), "/"), "/") {
			if strings.HasPrefix(seg, ".") {
				return "", false
			}
		}
	}
	candidate := filepath.Join(hostDir, filepath.FromSlash(asset))
	resolved, err := s.App.ResolveHostFile(candidate)
	if err != nil {
		return "", false
	}
	// Verify containment within hostDir immediately before any Lstat/redirect so
	// outside paths cannot produce 302/409 existence oracles.
	rel, err := filepath.Rel(hostDir, resolved)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return "", false
	}
	relSlash := filepath.ToSlash(rel)
	if s.App.IsBlockedHostPath(resolved) ||
		s.isBlockedHostAgentCredential(ctx, resolved) ||
		workspace.IsSensitiveEnvFile(filepath.Base(resolved)) ||
		isBlockedLocalPreviewAsset(hostDir, relSlash) {
		return "", false
	}
	if broadHostDir {
		info, statErr := os.Lstat(resolved)
		if statErr != nil || !isBroadHostPreviewAssetAllowed(relSlash, info.IsDir()) {
			return "", false
		}
	}
	return resolved, true
}

func (s *Server) serveIsolatedHostPreviewAsset(w http.ResponseWriter, r *http.Request, hostDir, rawAsset string, broadHostDir bool, cfg remoteproto.IsolatedPreviewConfig) {
	if evalDir, err := filepath.EvalSymlinks(hostDir); err == nil {
		hostDir = evalDir
	}
	asset := strings.TrimPrefix(strings.ReplaceAll(rawAsset, "\\", "/"), "/")
	if asset == "" {
		asset = "index.html"
	} else if strings.HasSuffix(asset, "/") {
		asset += "index.html"
	}
	resolved, ok := s.resolveHostPreviewAsset(r.Context(), hostDir, asset, broadHostDir)
	if !ok {
		writePreviewUnavailable(w, r, asset, http.StatusNotFound)
		return
	}
	if info, statErr := os.Lstat(resolved); statErr == nil {
		if workspace.IsCloudOnly(info) {
			writePreviewUnavailable(w, r, asset, http.StatusConflict)
			return
		}
		if info.IsDir() {
			if !strings.HasSuffix(r.URL.Path, "/") {
				redirectPreviewLocation(w, url.PathEscape(path.Base(asset))+"/")
				return
			}
			asset = path.Join(asset, "index.html")
			resolved, ok = s.resolveHostPreviewAsset(r.Context(), hostDir, asset, broadHostDir)
			if !ok {
				writePreviewUnavailable(w, r, asset, http.StatusNotFound)
				return
			}
			if idxInfo, idxErr := os.Lstat(resolved); idxErr == nil && workspace.IsCloudOnly(idxInfo) {
				writePreviewUnavailable(w, r, asset, http.StatusConflict)
				return
			}
		}
	}
	serveIsolatedLocalPreviewAsset(w, r, hostDir, asset, false, cfg)
}

func serveIsolatedLocalPreviewAsset(w http.ResponseWriter, r *http.Request, root, asset string, visualization bool, cfg remoteproto.IsolatedPreviewConfig) {
	asset = strings.TrimPrefix(strings.ReplaceAll(asset, "\\", "/"), "/")
	if asset == "" {
		asset = "index.html"
	} else if strings.HasSuffix(asset, "/") {
		asset += "index.html"
	}
	if isBlockedLocalPreviewAsset(root, asset) {
		writePreviewUnavailable(w, r, asset, http.StatusNotFound)
		return
	}
	file, mediaType, err := workspace.OpenAsset(root, asset)
	if errors.Is(err, workspace.ErrDirectory) {
		if !strings.HasSuffix(r.URL.Path, "/") {
			redirectPreviewLocation(w, url.PathEscape(path.Base(asset))+"/")
			return
		}
		asset = path.Join(asset, "index.html")
		if isBlockedLocalPreviewAsset(root, asset) {
			writePreviewUnavailable(w, r, asset, http.StatusNotFound)
			return
		}
		file, mediaType, err = workspace.OpenAsset(root, asset)
	}
	if err != nil {
		writePreviewUnavailable(w, r, asset, http.StatusNotFound)
		return
	}
	defer file.Close()

	ct := workspace.PreviewMediaType(asset, mediaType)
	w.Header().Set("Content-Type", ct)
	remoteproto.ApplyIsolatedPreviewHeaders(w.Header(), cfg)

	if isHTMLAssetPath(asset) {
		info, statErr := file.Stat()
		if statErr != nil {
			writePreviewUnavailable(w, r, asset, http.StatusNotFound)
			return
		}
		if visualization {
			if info.Size() > workspace.MaxFileBytes {
				writePreviewUnavailable(w, r, asset, http.StatusRequestEntityTooLarge)
				return
			}
			data, readErr := io.ReadAll(io.LimitReader(file, workspace.MaxFileBytes+1))
			if readErr != nil || len(data) > workspace.MaxFileBytes {
				writePreviewUnavailable(w, r, asset, http.StatusRequestEntityTooLarge)
				return
			}
			doc := make([]byte, 0, len(app.VisualizationHead)+len(data))
			doc = append(doc, app.VisualizationHead...)
			doc = append(doc, data...)
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusOK)
				return
			}
			_, _ = w.Write(remoteproto.InjectHTMLPreviewRuntime(doc))
			return
		}
		if info.Size() <= maxLocalPreviewInjectBytes {
			data, readErr := io.ReadAll(io.LimitReader(file, maxLocalPreviewInjectBytes+1))
			if readErr != nil {
				writePreviewUnavailable(w, r, asset, http.StatusNotFound)
				return
			}
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusOK)
				return
			}
			if len(data) <= maxLocalPreviewInjectBytes {
				data = remoteproto.InjectHTMLPreviewRuntime(data)
			}
			_, _ = w.Write(data)
			return
		}
	}

	http.ServeContent(w, r, "", time.Time{}, file)
}

func (s *Server) chatPreview(w http.ResponseWriter, r *http.Request) {
	s.serveChatPreview(w, r, r.PathValue("run"), r.URL.Query().Get("kind"))
}

func (s *Server) serveChatPreview(w http.ResponseWriter, r *http.Request, run, kind string) {
	rawPath := r.URL.Query().Get("path")
	image := kind == "image"
	if !image {
		if (kind != "html" && kind != "visualization") || !isHTMLAssetPath(rawPath) {
			http.NotFound(w, r)
			return
		}
	}
	visualization := kind == "visualization"
	var root app.PreviewRoot
	var relative string
	var singleFile string
	err := os.ErrNotExist

	if id := r.PathValue("attachment"); id != "" {
		file, lookupErr := s.App.Attachment(r.Context(), id)
		if lookupErr != nil || kind != "html" || rawPath != file.Name {
			http.NotFound(w, r)
			return
		}
		root = app.PreviewRoot{Dir: filepath.Dir(s.App.AttachmentPath(file))}
		relative, singleFile, err = file.Name, file.Name, nil
	} else if id := r.PathValue("provider"); id != "" {
		root, relative, err = s.App.ResolveSharedPreview(r.Context(), id, r.PathValue("id"), rawPath, image)
	} else if run != "" {
		root, relative, err = s.App.ResolveRunPreview(r.Context(), run, rawPath, image)
	}
	if visualization && err != nil {
		root, relative, err = s.App.ResolveVisualizationArtifact(r.Context(), rawPath)
		if err == nil {
			run = ""
		}
	}
	if image {
		if err != nil {
			http.NotFound(w, r)
			return
		}
		serveImageAsset(w, r, root.Dir, relative)
		return
	}

	download := r.URL.Query().Get("download") == "true"
	if download || r.URL.Query().Get("info") == "true" {
		if err == nil {
			file, _, openErr := workspace.OpenAsset(root.Dir, relative)
			if openErr == nil {
				defer file.Close()
				if download {
					w.Header().Set("Content-Type", "application/octet-stream")
					w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(relative)}))
					w.Header().Set("X-Content-Type-Options", "nosniff")
					w.Header().Set("Cache-Control", "no-store")
					http.ServeContent(w, r, "", time.Time{}, file)
					return
				}
				info := struct {
					Path        string `json:"path"`
					NeedsImages bool   `json:"needsImages,omitempty"`
				}{Path: filepath.Join(root.Dir, filepath.FromSlash(relative))}
				if r.PathValue("attachment") != "" {
					info.NeedsImages = workspace.HasRelativePreviewRasters(io.LimitReader(file, workspace.MaxFileBytes))
				}
				respond(w, info, nil)
				return
			}
		}
		http.NotFound(w, r)
		return
	}

	if err != nil {
		writePreviewUnavailable(w, r, rawPath, http.StatusNotFound)
		return
	}
	file, _, openErr := workspace.OpenAsset(root.Dir, relative)
	if openErr != nil {
		writePreviewUnavailable(w, r, rawPath, http.StatusNotFound)
		return
	}
	info, statErr := file.Stat()
	file.Close()
	if statErr != nil {
		writePreviewUnavailable(w, r, rawPath, http.StatusNotFound)
		return
	}
	if visualization && info.Size() > workspace.MaxFileBytes {
		writePreviewUnavailable(w, r, rawPath, http.StatusRequestEntityTooLarge)
		return
	}

	escaped := escapePreviewAssetPath(relative)
	target, ok := s.issueHTMLPreviewURL(r, htmlPreviewSession{
		rootDir:       root.Dir,
		singleFile:    singleFile,
		visualization: visualization,
	}, escaped)
	if !ok {
		writePreviewUnavailable(w, r, rawPath, http.StatusServiceUnavailable)
		return
	}
	redirectPreviewLocation(w, target)
}
