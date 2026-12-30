package httpapi

import (
	"bytes"
	"context"
	"errors"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"lever/internal/app"
	"lever/internal/model"
	"lever/internal/workspace"
)

func (s *Server) fileRoutes(mux *http.ServeMux, base string, resolve fileScopeResolver, protected string, onWrite func(context.Context, string)) {
	mux.HandleFunc("GET "+base+"/files/search", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		opts, err := workspace.ParseSearchQuery(q)
		if err != nil {
			respond(w, nil, &app.Error{Status: 400, Message: err.Error()})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		dirs, release, err := resolve(r.WithContext(ctx), false)
		if err != nil {
			respond(w, nil, err)
			return
		}
		defer release()
		if id := q.Get("root"); id != "" {
			path, err := workspace.Root(dirs, id)
			if err != nil {
				respond(w, nil, &app.Error{Status: 400, Message: err.Error()})
				return
			}
			dirs.Roots = []model.Root{{ID: id, Path: path}}
		}
		opts.CancelKey = strings.Join([]string{
			"local",
			base,
			r.PathValue("id"),
			q.Get("sessionId"),
			q.Get("workingCopyId"),
			q.Get("root"),
			q.Get("mode"),
		}, "\x00")
		v, err := workspace.SearchFilesWithOptions(ctx, dirs, opts)
		if errors.Is(err, workspace.ErrInvalidSearch) {
			err = &app.Error{Status: 400, Message: err.Error()}
		}
		respond(w, v, err)
	})
	mux.HandleFunc("GET "+base+"/files", func(w http.ResponseWriter, r *http.Request) {
		root, release, err := rootForRequest(r, resolve, r.Method != http.MethodGet && r.Method != http.MethodHead)
		if err != nil {
			respond(w, nil, err)
			return
		}
		defer release()
		dirPath := r.URL.Query().Get("path")
		workspace.DefaultWatcher.HintDir(root, dirPath)
		v, err := workspace.List(r.Context(), root, dirPath)
		respond(w, v, err)
	})
	mux.HandleFunc("POST "+base+"/files", func(w http.ResponseWriter, r *http.Request) {
		root, release, err := rootForRequest(r, resolve, r.Method != http.MethodGet && r.Method != http.MethodHead)
		if err != nil {
			respond(w, nil, err)
			return
		}
		defer release()
		var input struct {
			RootPath  string `json:"rootPath"`
			Directory bool   `json:"directory"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		if input.RootPath != root {
			respond(w, nil, &app.Error{Status: 409, Message: "Scope changed; reopen the directory before creating"})
			return
		}
		relPath := r.URL.Query().Get("path")
		v, err := workspace.CreateContext(r.Context(), root, relPath, input.Directory)
		switch {
		case errors.Is(err, os.ErrExist):
			err = &app.Error{Status: 409, Message: "A file or directory with this name already exists"}
		case errors.Is(err, workspace.ErrInvalidFile):
			err = &app.Error{Status: 400, Message: err.Error()}
		case errors.Is(err, os.ErrPermission):
			err = &app.Error{Status: 403, Message: err.Error()}
		}
		if err == nil {
			workspace.DefaultWatcher.NotifyPath(root, relPath, false)
			if onWrite != nil {
				onWrite(r.Context(), root)
			}
		}
		respond(w, v, err)
	})
	mux.HandleFunc("GET "+base+"/file", func(w http.ResponseWriter, r *http.Request) {
		root, release, err := rootForRequest(r, resolve, r.Method != http.MethodGet && r.Method != http.MethodHead)
		if err != nil {
			respond(w, nil, err)
			return
		}
		defer release()
		query := r.URL.Query()
		if expected := query.Get("rootPath"); expected != "" && expected != root {
			respond(w, nil, &app.Error{Status: 409, Message: "Scope changed; reopen the file before reloading"})
			return
		}
		download := query.Get("download") == "true"
		htmlPreview := query.Get("preview") == "html"
		relPath := query.Get("path")
		if relPath != "" && relPath != "." {
			workspace.DefaultWatcher.HintDir(root, path.Dir(strings.ReplaceAll(relPath, "\\", "/")))
		}
		if query.Get("raw") == "true" || download || htmlPreview {
			file, mediaType, err := workspace.OpenAsset(root, relPath)
			if err != nil {
				if errors.Is(err, workspace.ErrInvalidFile) {
					err = &app.Error{Status: 400, Message: err.Error()}
				}
				respond(w, nil, err)
				return
			}
			defer file.Close()
			if htmlPreview && !download && mediaType == "text/html" {
				target, ok := s.issueHTMLPreviewURL(r, htmlPreviewSession{rootDir: root}, escapePreviewAssetPath(relPath))
				if !ok {
					writePreviewUnavailable(w, r, relPath, http.StatusServiceUnavailable)
					return
				}
				redirectPreviewLocation(w, target)
				return
			}
			w.Header().Set("Content-Type", mediaType)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
			w.Header().Set("Cache-Control", "no-cache")
			if download || mediaType == "application/octet-stream" {
				w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(relPath)}))
			}
			http.ServeContent(w, r, "", time.Time{}, file)
			return
		}
		if query.Get("asset") == "true" {
			serveImageAsset(w, r, root, relPath)
			return
		}
		v, err := workspace.Read(root, relPath)
		if errors.Is(err, workspace.ErrUnsupportedPreview) {
			err = &app.Error{Status: http.StatusUnsupportedMediaType, Message: err.Error()}
		} else if errors.Is(err, workspace.ErrInvalidFile) {
			err = &app.Error{Status: 400, Message: err.Error()}
		}
		respond(w, v, err)
	})
	mux.HandleFunc("PUT "+base+"/file", func(w http.ResponseWriter, r *http.Request) {
		root, release, err := rootForRequest(r, resolve, r.Method != http.MethodGet && r.Method != http.MethodHead)
		if err != nil {
			respond(w, nil, err)
			return
		}
		defer release()
		var input model.FileWrite
		// A UTF-8 byte can expand to six bytes when JSON-escaped.
		if err := readLimit(w, r, &input, 6*workspace.MaxFileBytes+4096); err != nil {
			respond(w, nil, err)
			return
		}
		if input.RootPath != root {
			respond(w, nil, &app.Error{Status: 409, Message: "Scope changed; reopen the file before saving"})
			return
		}
		relPath := r.URL.Query().Get("path")
		v, err := workspace.WriteContext(r.Context(), root, relPath, input.Content, input.Version)
		switch {
		case errors.Is(err, workspace.ErrInvalidFile):
			err = &app.Error{Status: 400, Message: err.Error()}
		case errors.Is(err, os.ErrPermission):
			err = &app.Error{Status: 403, Message: err.Error()}
		}
		if err == nil {
			workspace.DefaultWatcher.NotifyPath(root, relPath, false)
			if onWrite != nil {
				onWrite(r.Context(), root)
			}
		}
		respond(w, v, err)
	})
	mux.HandleFunc("POST "+base+"/files/operation", func(w http.ResponseWriter, r *http.Request) {
		root, release, err := rootForRequest(r, resolve, true)
		if err != nil {
			respond(w, nil, err)
			return
		}
		defer release()
		var input struct {
			RootPath    string `json:"rootPath"`
			Operation   string `json:"operation"`
			Destination string `json:"destination"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		if input.RootPath != root {
			respond(w, nil, &app.Error{Status: 409, Message: "Scope changed; reopen the directory"})
			return
		}
		path := r.URL.Query().Get("path")
		if protected != "" && strings.EqualFold(path, protected) && (input.Operation == "move" || input.Operation == "delete") {
			respond(w, nil, &app.Error{Status: 400, Message: "SKILL.md must remain at the root of its skill directory"})
			return
		}
		entry, err := workspace.ChangeEntryContext(r.Context(), root, path, input.Operation, input.Destination)
		switch {
		case errors.Is(err, os.ErrExist):
			err = &app.Error{Status: 409, Message: "A file or directory with this name already exists"}
		case errors.Is(err, workspace.ErrInvalidFile):
			err = &app.Error{Status: 400, Message: err.Error()}
		case errors.Is(err, os.ErrPermission):
			err = &app.Error{Status: 403, Message: err.Error()}
		case errors.Is(err, os.ErrNotExist):
			err = &app.Error{Status: 404, Message: err.Error()}
		}
		if err == nil {
			switch input.Operation {
			case "delete":
				workspace.DefaultWatcher.NotifyPath(root, path, true)
			case "move":
				workspace.DefaultWatcher.NotifyPath(root, path, true)
				if entry.Path != "" {
					workspace.DefaultWatcher.NotifyPath(root, entry.Path, false)
				}
			default:
				targetPath := entry.Path
				if targetPath == "" {
					targetPath = path
				}
				workspace.DefaultWatcher.NotifyPath(root, targetPath, false)
			}
			if onWrite != nil {
				onWrite(r.Context(), root)
			}
		}
		respond(w, entry, err)
	})
}

func (s *Server) hostFileRoute(mux *http.ServeMux, a *app.App) {
	mux.HandleFunc("GET /api/host-files", func(w http.ResponseWriter, r *http.Request) {
		canonical, err := a.ResolveHostFile(r.URL.Query().Get("path"))
		if err != nil {
			respond(w, nil, err)
			return
		}
		v, err := workspace.ListHost(r.Context(), canonical, func(entry string) bool {
			return !a.IsBlockedHostPath(entry)
		})
		if errors.Is(err, workspace.ErrInvalidFile) {
			err = &app.Error{Status: 400, Message: err.Error()}
		}
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/host-file", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		canonical, err := a.ResolveHostFile(query.Get("path"))
		if err != nil {
			respond(w, nil, err)
			return
		}
		download := query.Get("download") == "true"
		htmlPreview := query.Get("preview") == "html"
		if query.Get("raw") == "true" || download || htmlPreview {
			file, mediaType, err := workspace.OpenHostAsset(canonical)
			if err != nil {
				if errors.Is(err, workspace.ErrInvalidFile) {
					err = &app.Error{Status: 400, Message: err.Error()}
				}
				respond(w, nil, err)
				return
			}
			defer file.Close()
			if htmlPreview && !download && mediaType == "text/html" {
				hostDir := filepath.Dir(canonical)
				sess := htmlPreviewSession{
					rootDir:      hostDir,
					hostCheck:    true,
					broadHostDir: isBroadHostPreviewDir(hostDir),
				}
				target, ok := s.issueHTMLPreviewURL(r, sess, escapePreviewAssetPath(filepath.Base(canonical)))
				if !ok {
					writePreviewUnavailable(w, r, canonical, http.StatusServiceUnavailable)
					return
				}
				redirectPreviewLocation(w, target)
				return
			}
			w.Header().Set("Content-Type", mediaType)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
			w.Header().Set("Cache-Control", "no-cache")
			if download || mediaType == "application/octet-stream" {
				w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(canonical)}))
			}
			http.ServeContent(w, r, "", time.Time{}, file)
			return
		}
		if query.Get("asset") == "true" {
			data, mediaType, err := workspace.ReadHostImage(canonical)
			writeImageAsset(w, r, data, mediaType, err)
			return
		}
		v, err := workspace.ReadHost(canonical)
		if errors.Is(err, workspace.ErrUnsupportedPreview) {
			err = &app.Error{Status: http.StatusUnsupportedMediaType, Message: err.Error()}
		} else if errors.Is(err, workspace.ErrInvalidFile) {
			err = &app.Error{Status: 400, Message: err.Error()}
		}
		respond(w, v, err)
	})
}

func isBroadHostPreviewDir(dir string) bool {
	clean := filepath.Clean(dir)
	if clean == "" || filepath.Dir(clean) == clean {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return false
	}
	candidates := []string{filepath.Clean(home)}
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		candidates = append(candidates, filepath.Clean(resolved))
	}
	for _, candidate := range candidates {
		if runtime.GOOS == "windows" {
			if strings.EqualFold(clean, candidate) {
				return true
			}
		} else if clean == candidate {
			return true
		}
	}
	return false
}

func serveImageAsset(w http.ResponseWriter, r *http.Request, root, path string) {
	data, mediaType, err := workspace.ReadImage(root, path)
	writeImageAsset(w, r, data, mediaType, err)
}

func writeImageAsset(w http.ResponseWriter, r *http.Request, data []byte, mediaType string, err error) {
	if err != nil {
		if errors.Is(err, workspace.ErrInvalidFile) {
			err = &app.Error{Status: 400, Message: err.Error()}
		}
		respond(w, nil, err)
		return
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

type fileScopeResolver func(r *http.Request, write bool) (model.Scope, func(), error)

func agentFileScope(a *app.App) fileScopeResolver {
	return func(r *http.Request, write bool) (model.Scope, func(), error) {
		query := r.URL.Query()
		return a.UseScope(r.Context(), r.PathValue("id"), query.Get("sessionId"), query.Get("workingCopyId"), write)
	}
}

func scope(r *http.Request, a *app.App, hold bool) (string, func(), error) {
	return rootForRequest(r, agentFileScope(a), hold)
}

func rootForRequest(r *http.Request, resolve fileScopeResolver, write bool) (string, func(), error) {
	dirs, release, err := resolve(r, write)
	if err != nil {
		return "", nil, err
	}
	id := r.URL.Query().Get("root")
	if id == "" {
		id = dirs.PrimaryRootID
	}
	root, err := workspace.Root(dirs, id)
	if err != nil {
		release()
		return "", nil, &app.Error{Status: 400, Message: err.Error()}
	}
	return root, release, nil
}
