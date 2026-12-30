package remote

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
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
	"lever/internal/model"
	"lever/internal/workspace"
)

type peerFilePreviewScope struct {
	Root          string `json:"r,omitempty"`
	SessionID     string `json:"s,omitempty"`
	WorkingCopyID string `json:"w,omitempty"`
}

func encodePeerFilePreviewScope(root, sessionID, workingCopyID string) string {
	if root == "" && sessionID == "" && workingCopyID == "" {
		return "_"
	}
	raw, _ := json.Marshal(peerFilePreviewScope{Root: root, SessionID: sessionID, WorkingCopyID: workingCopyID})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodePeerFilePreviewScope(encoded string) (peerFilePreviewScope, bool) {
	if encoded == "_" {
		return peerFilePreviewScope{}, true
	}
	var scope peerFilePreviewScope
	if encoded == "" || len(encoded) > 1024 {
		return scope, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return scope, false
	}
	if json.Unmarshal(raw, &scope) != nil {
		return scope, false
	}
	return scope, true
}

type peerVisualizationScope struct {
	Run     string `json:"r,omitempty"`
	RootKey string `json:"k"`
}

func encodePeerVisualizationScope(run, rootKey string) string {
	raw, _ := json.Marshal(peerVisualizationScope{Run: run, RootKey: rootKey})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodePeerVisualizationScope(encoded string) (peerVisualizationScope, bool) {
	var scope peerVisualizationScope
	if encoded == "" || len(encoded) > 1024 {
		return scope, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || json.Unmarshal(raw, &scope) != nil || scope.RootKey == "" {
		return scope, false
	}
	return scope, true
}

func isPeerHTMLAssetPath(name string) bool {
	ext := filepath.Ext(name)
	return strings.EqualFold(ext, ".html") || strings.EqualFold(ext, ".htm")
}

func encodePeerHostPreviewRoot(dir string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(dir))
}

func decodePeerHostPreviewRoot(encoded string) (string, bool) {
	if encoded == "" || len(encoded) > 8192 {
		return "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", false
	}
	dir := string(raw)
	if !filepath.IsAbs(dir) || strings.ContainsRune(dir, 0) {
		return "", false
	}
	return dir, true
}

func escapePeerPreviewPath(rel string) string {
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

func isBrowserHTMLPreviewRequest(r *http.Request) bool {
	dest := r.Header.Get("Sec-Fetch-Dest")
	if dest == "iframe" || dest == "document" {
		return true
	}
	if dest != "" {
		return false
	}
	// Plain HTTP non-localhost origins (e.g. LAN/VPN Hub) omit Fetch Metadata
	// headers; browsers still send Accept: text/html on document/iframe loads,
	// whereas mobile binary fetches and API clients do not.
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html")
}

func redirectPeerPreview(w http.ResponseWriter, relativeLocation string) {
	w.Header().Set("Location", relativeLocation)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusFound)
}

func (q *peerRequest) resolveFileScope(r *http.Request, sessionID, workingCopyID string, write bool) (model.Scope, func(), error) {
	if sessionID != "" {
		if _, err := q.target(r.Context(), "session", sessionID); err != nil {
			return model.Scope{}, nil, err
		}
	}
	return q.host.App.UseScope(r.Context(), r.PathValue("id"), sessionID, workingCopyID, write)
}

func (q *peerRequest) fileRoot(r *http.Request, write bool) (string, string, func(), error) {
	query := r.URL.Query()
	scope, release, err := q.resolveFileScope(r, query.Get("sessionId"), query.Get("workingCopyId"), write)
	if err != nil {
		return "", "", nil, err
	}
	rootID := query.Get("root")
	if rootID == "" {
		rootID = scope.PrimaryRootID
	}
	root, err := workspace.Root(scope, rootID)
	if err != nil {
		release()
		return "", "", nil, os.ErrPermission
	}
	dataDir, err := workspace.Canonical(q.host.App.Store.Dir)
	if err != nil {
		release()
		return "", "", nil, err
	}
	return root, dataDir, release, nil
}

func (q *peerRequest) files(_ http.ResponseWriter, r *http.Request) (any, error) {
	root, dataDir, release, err := q.fileRoot(r, false)
	if err != nil {
		return nil, err
	}
	defer release()
	dirPath := r.URL.Query().Get("path")
	workspace.DefaultWatcher.HintDir(root, dirPath)
	return workspace.PeerList(r.Context(), root, dirPath, dataDir)
}

func (q *peerRequest) file(w http.ResponseWriter, r *http.Request) (any, error) {
	root, dataDir, release, err := q.fileRoot(r, r.Method != http.MethodGet && r.Method != http.MethodHead)
	if err != nil {
		return nil, err
	}
	defer release()
	query := r.URL.Query()
	if expected := query.Get("rootPath"); expected != "" && expected != root {
		return nil, &app.Error{Status: 409, Message: "Workspace changed. Reopen the file."}
	}
	if r.Method == http.MethodGet && (query.Get("raw") == "true" || query.Get("asset") == "true" || query.Get("download") == "true" || query.Get("preview") == "html") {
		if query.Get("preview") == "html" && query.Get("download") != "true" && query.Get("raw") != "true" && isBrowserHTMLPreviewRequest(r) {
			relPath := query.Get("path")
			f, mediaType, openErr := workspace.OpenPeerAsset(root, relPath, dataDir)
			if openErr != nil {
				return nil, openErr
			}
			f.Close()
			if mediaType == "text/html" {
				scopeKey := encodePeerFilePreviewScope(query.Get("root"), query.Get("sessionId"), query.Get("workingCopyId"))
				redirectPeerPreview(w, "file-preview/"+scopeKey+"/"+escapePeerPreviewPath(relPath))
				return nil, nil
			}
		}
		return nil, servePeerAsset(w, r, root, query.Get("path"), dataDir, "")
	}
	var write *model.FileWrite
	if r.Method == http.MethodPut {
		if q.policy.readOnly {
			return nil, os.ErrPermission
		}
		write = new(model.FileWrite)
		if err = peerBody(w, r, write); err != nil {
			return nil, err
		}
		if write.RootPath != root {
			return nil, &app.Error{Status: 409, Message: "Workspace changed. Reopen the file."}
		}
	}
	relPath := r.URL.Query().Get("path")
	if r.Method == http.MethodGet && relPath != "" && relPath != "." {
		workspace.DefaultWatcher.HintDir(root, path.Dir(strings.ReplaceAll(relPath, "\\", "/")))
	}
	file, err := workspace.PeerFileContext(r.Context(), root, relPath, dataDir, write)
	if errors.Is(err, workspace.ErrInvalidFile) || errors.Is(err, workspace.ErrUnsupportedPreview) {
		return nil, &app.Error{Status: 400, Message: err.Error()}
	}
	if err == nil && write != nil {
		workspace.DefaultWatcher.NotifyPath(root, relPath, false)
	}
	return file, err
}

func (q *peerRequest) filePreviewAsset(w http.ResponseWriter, r *http.Request) (any, error) {
	scopeKey, ok := decodePeerFilePreviewScope(r.PathValue("scopeKey"))
	if !ok {
		return nil, os.ErrNotExist
	}
	scope, release, err := q.resolveFileScope(r, scopeKey.SessionID, scopeKey.WorkingCopyID, false)
	if err != nil {
		return nil, err
	}
	defer release()
	rootID := scopeKey.Root
	if rootID == "" {
		rootID = scope.PrimaryRootID
	}
	root, err := workspace.Root(scope, rootID)
	if err != nil {
		return nil, os.ErrPermission
	}
	dataDir, err := workspace.Canonical(q.host.App.Store.Dir)
	if err != nil {
		return nil, err
	}
	return nil, q.servePeerPreviewAsset(w, r, root, r.PathValue("asset"), dataDir, false, false)
}

func (q *peerRequest) hostFiles(_ http.ResponseWriter, r *http.Request) (any, error) {
	a := q.host.App
	canonical, err := a.ResolvePeerHostFile(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		return nil, err
	}
	entries, err := workspace.PeerListHost(r.Context(), canonical, func(entry string) bool {
		return !a.IsBlockedPeerHostPath(r.Context(), entry)
	})
	if errors.Is(err, workspace.ErrInvalidFile) {
		return nil, &app.Error{Status: 400, Message: err.Error()}
	}
	return entries, err
}

func (q *peerRequest) hostFile(w http.ResponseWriter, r *http.Request) (any, error) {
	query := r.URL.Query()
	canonical, err := q.host.App.ResolvePeerHostFile(r.Context(), query.Get("path"))
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(canonical)
	if err != nil {
		return nil, err
	}
	if workspace.IsCloudOnly(info) {
		return nil, workspace.ErrCloudOnly
	}
	if info.IsDir() {
		return nil, workspace.ErrDirectory
	}
	raw := query.Get("raw") == "true"
	asset := query.Get("asset") == "true"
	download := query.Get("download") == "true"
	htmlPreview := query.Get("preview") == "html"
	if raw || asset || download || htmlPreview {
		hostDir := filepath.Dir(canonical)
		base := filepath.Base(canonical)
		if htmlPreview && !download && !raw && isBrowserHTMLPreviewRequest(r) {
			f, mediaType, openErr := workspace.OpenPeerAsset(hostDir, base, "")
			if openErr != nil {
				return nil, openErr
			}
			f.Close()
			if mediaType == "text/html" {
				redirectPeerPreview(w, "host-file-preview/"+encodePeerHostPreviewRoot(hostDir)+"/"+escapePeerPreviewPath(base))
				return nil, nil
			}
		}
		kind := ""
		if asset && !raw && !download && !htmlPreview {
			kind = "image"
		}
		err = servePeerAsset(w, r, hostDir, base, "", kind)
		if errors.Is(err, workspace.ErrInvalidFile) {
			return nil, &app.Error{Status: 400, Message: err.Error()}
		}
		return nil, err
	}
	file, err := workspace.PeerReadHost(canonical)
	switch {
	case errors.Is(err, workspace.ErrInvalidFile), errors.Is(err, workspace.ErrUnsupportedPreview):
		return nil, &app.Error{Status: 400, Message: err.Error()}
	}
	return file, err
}

func (q *peerRequest) hostFilePreviewAsset(w http.ResponseWriter, r *http.Request) (any, error) {
	hostDir, ok := decodePeerHostPreviewRoot(r.PathValue("rootKey"))
	if !ok {
		return nil, os.ErrNotExist
	}
	asset := strings.TrimPrefix(strings.ReplaceAll(r.PathValue("asset"), "\\", "/"), "/")
	if asset == "" {
		asset = "index.html"
	} else if strings.HasSuffix(asset, "/") {
		asset += "index.html"
	}
	candidate := filepath.Join(hostDir, filepath.FromSlash(asset))
	resolved, err := q.host.App.ResolvePeerHostFile(r.Context(), candidate)
	if err != nil {
		return nil, err
	}
	if info, statErr := os.Lstat(resolved); statErr == nil {
		if workspace.IsCloudOnly(info) {
			return nil, workspace.ErrCloudOnly
		}
		if info.IsDir() {
			if !strings.HasSuffix(r.URL.Path, "/") {
				redirectPeerPreview(w, url.PathEscape(path.Base(asset))+"/")
				return nil, nil
			}
			asset = path.Join(asset, "index.html")
			resolved, err = q.host.App.ResolvePeerHostFile(r.Context(), filepath.Join(hostDir, filepath.FromSlash(asset)))
			if err != nil {
				return nil, err
			}
			if idxInfo, idxErr := os.Lstat(resolved); idxErr == nil && workspace.IsCloudOnly(idxInfo) {
				return nil, workspace.ErrCloudOnly
			}
		}
	}
	rel, err := filepath.Rel(hostDir, resolved)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return nil, os.ErrNotExist
	}
	return nil, q.servePeerPreviewAsset(w, r, hostDir, asset, "", true, false)
}

func (q *peerRequest) runPreview(w http.ResponseWriter, r *http.Request) (any, error) {
	return q.serveChatPreview(w, r, r.PathValue("id"), r.URL.Query().Get("kind"), false)
}

func (q *peerRequest) visualizationPreview(w http.ResponseWriter, r *http.Request) (any, error) {
	runID := r.URL.Query().Get("run")
	if runID != "" {
		if _, err := q.target(r.Context(), "run", runID); err != nil {
			return nil, err
		}
	}
	return q.serveChatPreview(w, r, runID, "visualization", true)
}

func (q *peerRequest) serveChatPreview(w http.ResponseWriter, r *http.Request, runID, kind string, standaloneViz bool) (any, error) {
	a := q.host.App
	if kind != "image" && kind != "html" && kind != "visualization" && kind != "asset" {
		return nil, os.ErrNotExist
	}
	dataDir, err := workspace.Canonical(a.Store.Dir)
	if err != nil {
		return nil, err
	}
	rawPath := r.URL.Query().Get("path")
	isImage := kind == "image"
	isViz := kind == "visualization"

	var found app.PreviewRoot
	var rel string
	err = os.ErrNotExist
	if runID != "" {
		found, rel, err = a.ResolveRunPreview(r.Context(), runID, rawPath, isImage)
	}
	if err != nil && isViz {
		found, rel, err = a.ResolveVisualizationArtifact(r.Context(), rawPath)
		if err == nil {
			runID = ""
		}
	}
	if err != nil {
		return nil, err
	}

	isWorkspaceRoot := strings.HasPrefix(found.Key, "w")
	assetDataDir := dataDir
	checkHostBlock := false
	if !isWorkspaceRoot {
		full := filepath.Join(found.Dir, filepath.FromSlash(rel))
		if a.IsBlockedPeerHostPath(r.Context(), full) {
			return nil, os.ErrNotExist
		}
		if dirInfo, statErr := os.Lstat(found.Dir); statErr == nil && workspace.IsCloudOnly(dirInfo) {
			return nil, workspace.ErrCloudOnly
		}
		if info, statErr := os.Lstat(full); statErr == nil && workspace.IsCloudOnly(info) {
			return nil, workspace.ErrCloudOnly
		}
		assetDataDir = ""
		checkHostBlock = true
	}

	if isImage && !isWorkspaceRoot {
		data, mediaType, readErr := workspace.ReadImage(found.Dir, rel)
		if readErr != nil {
			return nil, readErr
		}
		if r.URL.Query().Get("info") == "true" {
			w.Header().Set("Content-Type", "application/json")
			writeLANJSON(w, r, map[string]string{"path": filepath.Join(found.Dir, filepath.FromSlash(rel))})
			return nil, nil
		}
		w.Header().Set("Content-Type", mediaType)
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-cache")
		if r.URL.Query().Get("download") == "true" {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(rel)}))
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
		return nil, nil
	}

	if kind == "asset" {
		return nil, q.servePeerPreviewAsset(w, r, found.Dir, rel, assetDataDir, checkHostBlock, false)
	}
	if (kind == "html" || isViz) &&
		r.URL.Query().Get("info") != "true" &&
		r.URL.Query().Get("download") != "true" &&
		isBrowserHTMLPreviewRequest(r) {
		f, mediaType, openErr := workspace.OpenPeerAsset(found.Dir, rel, assetDataDir)
		if openErr != nil {
			return nil, openErr
		}
		info, statErr := f.Stat()
		f.Close()
		if statErr != nil {
			return nil, statErr
		}
		if mediaType != "text/html" {
			return nil, os.ErrNotExist
		}
		if isViz && info.Size() > workspace.MaxFileBytes {
			return nil, &app.Error{Status: http.StatusRequestEntityTooLarge, Message: http.StatusText(http.StatusRequestEntityTooLarge)}
		}
		escaped := escapePeerPreviewPath(rel)
		if standaloneViz {
			scopeKey := encodePeerVisualizationScope(runID, found.Key)
			redirectPeerPreview(w, "visualizations/fs/"+scopeKey+"/"+escaped)
			return nil, nil
		}
		prefix := "preview/fs/"
		if isViz {
			prefix = "preview/viz/"
		}
		redirectPeerPreview(w, prefix+found.Key+"/"+escaped)
		return nil, nil
	}
	return nil, servePeerAsset(w, r, found.Dir, rel, assetDataDir, kind)
}

func (q *peerRequest) runPreviewAsset(w http.ResponseWriter, r *http.Request) (any, error) {
	a := q.host.App
	runID := r.PathValue("id")
	rootKey := r.PathValue("rootKey")
	visualization := strings.Contains(r.Pattern, "/preview/viz/") || strings.Contains(r.URL.Path, "/preview/viz/")
	var rootDir string
	var err error
	if visualization && strings.HasPrefix(rootKey, "v") {
		rootDir, err = a.VisualizationRootByKey(r.Context(), rootKey)
	} else {
		rootDir, err = a.RunPreviewRootByKey(r.Context(), runID, rootKey)
	}
	if err != nil {
		return nil, err
	}
	isWorkspaceRoot := strings.HasPrefix(rootKey, "w")
	dataDir := ""
	if isWorkspaceRoot {
		dataDir, err = workspace.Canonical(a.Store.Dir)
		if err != nil {
			return nil, err
		}
	}
	return nil, q.servePeerPreviewAsset(w, r, rootDir, r.PathValue("asset"), dataDir, !isWorkspaceRoot, visualization)
}

func (q *peerRequest) visualizationPreviewAsset(w http.ResponseWriter, r *http.Request) (any, error) {
	a := q.host.App
	scope, ok := decodePeerVisualizationScope(r.PathValue("scopeKey"))
	if !ok {
		return nil, os.ErrNotExist
	}
	var rootDir string
	var err error
	if scope.Run != "" && !strings.HasPrefix(scope.RootKey, "v") {
		if _, err = q.target(r.Context(), "run", scope.Run); err != nil {
			return nil, err
		}
		rootDir, err = a.RunPreviewRootByKey(r.Context(), scope.Run, scope.RootKey)
	} else {
		rootDir, err = a.VisualizationRootByKey(r.Context(), scope.RootKey)
	}
	if err != nil {
		return nil, err
	}
	isWorkspaceRoot := strings.HasPrefix(scope.RootKey, "w")
	dataDir := ""
	if isWorkspaceRoot {
		dataDir, err = workspace.Canonical(a.Store.Dir)
		if err != nil {
			return nil, err
		}
	}
	return nil, q.servePeerPreviewAsset(w, r, rootDir, r.PathValue("asset"), dataDir, !isWorkspaceRoot, true)
}

func (q *peerRequest) servePeerPreviewAsset(w http.ResponseWriter, r *http.Request, root, asset, dataDir string, checkHostBlock, visualization bool) error {
	asset = strings.TrimPrefix(strings.ReplaceAll(asset, "\\", "/"), "/")
	if asset == "" {
		asset = "index.html"
	} else if strings.HasSuffix(asset, "/") {
		asset += "index.html"
	}
	if checkHostBlock && q.host.App.IsBlockedPeerHostPath(r.Context(), filepath.Join(root, filepath.FromSlash(asset))) {
		return os.ErrNotExist
	}
	file, mediaType, err := workspace.OpenPeerAsset(root, asset, dataDir)
	if errors.Is(err, workspace.ErrDirectory) {
		if !strings.HasSuffix(r.URL.Path, "/") {
			redirectPeerPreview(w, url.PathEscape(path.Base(asset))+"/")
			return nil
		}
		asset = path.Join(asset, "index.html")
		if checkHostBlock && q.host.App.IsBlockedPeerHostPath(r.Context(), filepath.Join(root, filepath.FromSlash(asset))) {
			return os.ErrNotExist
		}
		file, mediaType, err = workspace.OpenPeerAsset(root, asset, dataDir)
	}
	if err != nil {
		return err
	}
	defer file.Close()
	if visualization && isPeerHTMLAssetPath(asset) {
		return serveVisualizationHTML(w, file)
	}
	w.Header().Set("Content-Type", workspace.PreviewMediaType(asset, mediaType))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "", time.Time{}, file)
	return nil
}

func serveVisualizationHTML(w http.ResponseWriter, file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() > workspace.MaxFileBytes {
		return &app.Error{Status: http.StatusRequestEntityTooLarge, Message: http.StatusText(http.StatusRequestEntityTooLarge)}
	}
	data, err := io.ReadAll(io.LimitReader(file, workspace.MaxFileBytes+1))
	if err != nil {
		return err
	}
	if len(data) > workspace.MaxFileBytes {
		return &app.Error{Status: http.StatusRequestEntityTooLarge, Message: http.StatusText(http.StatusRequestEntityTooLarge)}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, app.VisualizationHead)
	_, _ = w.Write(data)
	return nil
}

func servePeerAsset(w http.ResponseWriter, r *http.Request, root, rel, dataDir, kind string) error {
	file, mediaType, err := workspace.OpenPeerAsset(root, rel, dataDir)
	if err != nil {
		return err
	}
	defer file.Close()
	if (kind == "image" && !strings.HasPrefix(mediaType, "image/")) || ((kind == "html" || kind == "visualization") && mediaType != "text/html") {
		return os.ErrNotExist
	}
	if kind != "" && r.URL.Query().Get("info") == "true" {
		w.Header().Set("Content-Type", "application/json")
		writeLANJSON(w, r, map[string]string{"path": filepath.Join(root, filepath.FromSlash(rel))})
		return nil
	}
	query := r.URL.Query()
	if query.Get("download") == "true" || mediaType == "application/octet-stream" {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(rel)}))
	} else if mediaType == "text/html" && query.Get("raw") != "true" && (kind == "html" || kind == "visualization" || query.Get("preview") == "html") {
		if kind == "visualization" {
			return serveVisualizationHTML(w, file)
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
	} else {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", mediaType)
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:")
	}
	http.ServeContent(w, r, "", time.Time{}, file)
	return nil
}

func (q *peerRequest) searchFiles(_ http.ResponseWriter, r *http.Request) (any, error) {
	query := r.URL.Query()
	opts, err := workspace.ParseSearchQuery(query)
	if err != nil {
		return nil, &app.Error{Status: 400, Message: err.Error()}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	scope, release, err := q.resolveFileScope(r.WithContext(ctx), query.Get("sessionId"), query.Get("workingCopyId"), false)
	if err != nil {
		return nil, err
	}
	defer release()
	if id := query.Get("root"); id != "" {
		rootPath, err := workspace.Root(scope, id)
		if err != nil {
			return nil, os.ErrPermission
		}
		scope.Roots = []model.Root{{ID: id, Path: rootPath}}
	}
	dataDir, err := workspace.Canonical(q.host.App.Store.Dir)
	if err != nil {
		return nil, err
	}
	opts.DataDir = dataDir
	opts.CancelKey = strings.Join([]string{
		"peer",
		q.actor.device,
		r.PathValue("id"),
		query.Get("sessionId"),
		query.Get("workingCopyId"),
		query.Get("root"),
		query.Get("mode"),
	}, "\x00")
	res, err := workspace.PeerSearchFilesWithOptions(ctx, scope, opts)
	if errors.Is(err, workspace.ErrInvalidSearch) {
		return nil, &app.Error{Status: 400, Message: err.Error()}
	}
	return res, err
}

func (q *peerRequest) changeFile(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	root, data, release, err := q.fileRoot(r, true)
	if err != nil {
		return nil, err
	}
	defer release()
	var in struct {
		RootPath    string `json:"rootPath"`
		Directory   bool   `json:"directory"`
		Operation   string `json:"operation"`
		Destination string `json:"destination"`
	}
	if err = peerBody(w, r, &in); err != nil {
		return nil, err
	}
	if root != in.RootPath {
		return nil, &app.Error{Status: 409, Message: "Workspace changed. Reopen the directory."}
	}
	relPath := r.URL.Query().Get("path")
	var entry model.FileEntry
	if r.Pattern == "POST /peer/v1/agents/{id}/files" {
		entry, err = workspace.PeerCreateContext(r.Context(), root, relPath, data, in.Directory)
	} else {
		entry, err = workspace.PeerChangeContext(r.Context(), root, relPath, data, in.Operation, in.Destination)
	}
	if errors.Is(err, os.ErrExist) {
		return nil, &app.Error{Status: 409, Message: "Destination already exists"}
	}
	if errors.Is(err, workspace.ErrInvalidFile) {
		return nil, &app.Error{Status: 400, Message: err.Error()}
	}
	if err == nil {
		if r.Pattern == "POST /peer/v1/agents/{id}/files" {
			workspace.DefaultWatcher.NotifyPath(root, relPath, false)
		} else {
			switch in.Operation {
			case "delete":
				workspace.DefaultWatcher.NotifyPath(root, relPath, true)
			case "move":
				workspace.DefaultWatcher.NotifyPath(root, relPath, true)
				if entry.Path != "" {
					workspace.DefaultWatcher.NotifyPath(root, entry.Path, false)
				}
			default:
				targetPath := entry.Path
				if targetPath == "" {
					targetPath = relPath
				}
				workspace.DefaultWatcher.NotifyPath(root, targetPath, false)
			}
		}
	}
	return entry, err
}
