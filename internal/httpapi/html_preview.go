package httpapi

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"lever/internal/app"
	"lever/internal/remoteproto"
	"lever/internal/workspace"
)

const maxLocalPreviewInjectBytes = 16 << 20

func isHTMLAssetPath(name string) bool {
	ext := filepath.Ext(name)
	return strings.EqualFold(ext, ".html") || strings.EqualFold(ext, ".htm")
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
	pv := s.pluginViews
	if pv == nil {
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
	pv.mu.Lock()
	for k, existing := range pv.previews {
		if now.Sub(existing.lastUsed) > htmlPreviewSessionTTL {
			delete(pv.previews, k)
		}
	}
	if len(pv.previews) >= maxHTMLPreviewSessions {
		var oldestKey string
		var oldestTime time.Time
		for k, existing := range pv.previews {
			if oldestKey == "" || existing.lastUsed.Before(oldestTime) {
				oldestKey, oldestTime = k, existing.lastUsed
			}
		}
		if oldestKey != "" {
			delete(pv.previews, oldestKey)
		}
	}
	stored := entry
	pv.previews[token] = &stored
	pv.mu.Unlock()

	return pv.origin + "/p/" + token + "/" + escapedAsset, true
}

func (s *Server) serveIsolatedHTMLPreview(w http.ResponseWriter, r *http.Request, pv *pluginViewServer) {
	token := r.PathValue("token")
	asset := r.PathValue("asset")
	now := time.Now()

	pv.mu.Lock()
	sess, ok := pv.previews[token]
	var entry htmlPreviewSession
	if ok {
		if now.Sub(sess.lastUsed) > htmlPreviewSessionTTL {
			delete(pv.previews, token)
			ok = false
		} else {
			sess.lastUsed = now
			entry = *sess
		}
	}
	pv.mu.Unlock()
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
		serveIsolatedLocalPreviewAsset(w, r, entry.rootDir, entry.singleFile, false, cfg)
		return
	}

	if entry.hostCheck {
		s.serveIsolatedHostPreviewAsset(w, r, entry.rootDir, asset, cfg)
		return
	}

	serveIsolatedLocalPreviewAsset(w, r, entry.rootDir, asset, entry.visualization, cfg)
}

func (s *Server) serveIsolatedHostPreviewAsset(w http.ResponseWriter, r *http.Request, hostDir, rawAsset string, cfg remoteproto.IsolatedPreviewConfig) {
	asset := strings.TrimPrefix(strings.ReplaceAll(rawAsset, "\\", "/"), "/")
	if asset == "" {
		asset = "index.html"
	} else if strings.HasSuffix(asset, "/") {
		asset += "index.html"
	}
	resolved, err := s.App.ResolveHostFile(filepath.Join(hostDir, filepath.FromSlash(asset)))
	if err != nil {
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
			resolved, err = s.App.ResolveHostFile(filepath.Join(hostDir, filepath.FromSlash(asset)))
			if err != nil {
				writePreviewUnavailable(w, r, asset, http.StatusNotFound)
				return
			}
			if idxInfo, idxErr := os.Lstat(resolved); idxErr == nil && workspace.IsCloudOnly(idxInfo) {
				writePreviewUnavailable(w, r, asset, http.StatusConflict)
				return
			}
		}
	}
	rel, err := filepath.Rel(hostDir, resolved)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		writePreviewUnavailable(w, r, asset, http.StatusNotFound)
		return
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
	file, mediaType, err := workspace.OpenAsset(root, asset)
	if errors.Is(err, workspace.ErrDirectory) {
		if !strings.HasSuffix(r.URL.Path, "/") {
			redirectPreviewLocation(w, url.PathEscape(path.Base(asset))+"/")
			return
		}
		asset = path.Join(asset, "index.html")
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
