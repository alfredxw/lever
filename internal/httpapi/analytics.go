package httpapi

import (
	"bufio"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"lever/internal/analytics"
	"lever/internal/app"
)

type frontendAnalyticsPayload struct {
	Type      string `json:"type"`
	Surface   string `json:"surface,omitempty"`
	Feature   string `json:"feature,omitempty"`
	Operation string `json:"operation,omitempty"`
	Setting   string `json:"setting,omitempty"`
	Value     string `json:"value,omitempty"`
	ErrorKind string `json:"errorKind,omitempty"`
}

func (s *Server) analyticsRoutes(mux *http.ServeMux) {
	a := s.App
	mux.HandleFunc("GET /api/settings/analytics", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, a.AnalyticsPreferences(), nil)
	})
	mux.HandleFunc("PUT /api/settings/analytics", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SetAnalyticsEnabled(in.Enabled)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/analytics/event", func(w http.ResponseWriter, r *http.Request) {
		var in frontendAnalyticsPayload
		if err := readLimit(w, r, &in, 8<<10); err != nil {
			respond(w, nil, err)
			return
		}
		svc := a.Analytics()
		switch in.Type {
		case "app_opened":
			surface := frontendSurface(in.Surface, r)
			svc.RecordAppOpened(surface)
		case "feature_used":
			feature := analytics.Feature(in.Feature)
			if !analytics.ValidFrontendUse(feature, in.Operation) {
				respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "Unsupported analytics feature signal"})
				return
			}
			svc.RecordFeatureUse(feature, in.Operation, analytics.TriggerUser, frontendSurface(in.Surface, r))
		case "settings_changed":
			if !analytics.ValidSetting(in.Setting, in.Value) {
				respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "Unsupported analytics setting signal"})
				return
			}
			svc.SettingChanged(in.Setting, in.Value)
		case "frontend_error":
			kind := analytics.ErrorCode(in.ErrorKind)
			if !kind.ValidFrontend() {
				respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "Unsupported analytics error kind"})
				return
			}
			svc.RecordFrontendError(kind)
		default:
			respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "Unsupported analytics event type"})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func frontendSurface(explicit string, r *http.Request) analytics.Surface {
	switch explicit {
	case "desktop":
		return analytics.SurfaceDesktop
	case "web":
		return analytics.SurfaceWeb
	}
	if r != nil {
		switch r.Header.Get("X-Lever-Surface") {
		case "desktop":
			return analytics.SurfaceDesktop
		case "web":
			return analytics.SurfaceWeb
		}
	}
	return analytics.SurfaceWeb
}

func requestSurfaceContext(r *http.Request) *http.Request {
	surface := frontendSurface("", r)
	return r.WithContext(app.WithAnalyticsSurface(r.Context(), surface))
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if !r.wrote {
		r.status = code
		r.wrote = true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if !r.wrote {
		r.status = http.StatusOK
		r.wrote = true
	}
	return r.ResponseWriter.Write(b)
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := r.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func (s *Server) analyticsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = requestSurfaceContext(r)
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		op, feature, tracked := classifyAPIOperation(r.Method, r.URL.Path)
		defer func() {
			if recovered := recover(); recovered != nil {
				if recovered == http.ErrAbortHandler {
					panic(recovered)
				}
				slog.Error("api_handler_panic", "operation", op, "panic", recovered)
				s.App.Analytics().RecordPanic(op)
				if !rec.wrote {
					http.Error(w, "Internal server error", http.StatusInternalServerError)
				}
			}
		}()
		next.ServeHTTP(rec, r)
		if !tracked || rec.status < 400 || rec.status == http.StatusUnauthorized || r.Context().Err() != nil {
			return
		}
		s.App.Analytics().RecordAPIError(op, feature, rec.status, "")
	})
}

func classifyAPIOperation(method, path string) (string, analytics.Feature, bool) {
	switch {
	case method == http.MethodGet && path == "/api/overview":
		return "overview", "", true
	case method == http.MethodPost && path == "/api/send":
		return "send_message", analytics.FeatureChat, true
	case method == http.MethodPost && path == "/api/comparisons":
		return "send_comparison", analytics.FeatureCompare, true
	case path == "/api/agents" || strings.HasPrefix(path, "/api/agents/"):
		switch {
		case strings.HasSuffix(path, "/diff") || strings.HasSuffix(path, "/changes"):
			return "agent_diff", analytics.FeatureReview, true
		case strings.HasSuffix(path, "/files") || strings.Contains(path, "/file"):
			if method != http.MethodGet {
				return "agent_file_write", analytics.FeatureReview, true
			}
			return "agent_file_read", analytics.FeatureReview, true
		case strings.HasSuffix(path, "/terminal"):
			return "agent_terminal", analytics.FeatureReview, true
		case strings.Contains(path, "/worktrees"):
			return "agent_worktree", analytics.FeatureReview, true
		case method == http.MethodPost || method == http.MethodPut || method == http.MethodDelete:
			return "agent_mutate", analytics.FeatureChat, true
		}
	case path == "/api/providers" || strings.HasPrefix(path, "/api/providers/"):
		if method != http.MethodGet {
			return "provider_mutate", analytics.FeaturePlugin, true
		}
	case strings.HasPrefix(path, "/api/tasks/automations"):
		if method != http.MethodGet {
			return "automation_mutate", analytics.FeatureAutomation, true
		}
	case strings.HasPrefix(path, "/api/tasks/") || path == "/api/tasks":
		if method != http.MethodGet {
			return "works_mutate", analytics.FeatureWorks, true
		}
	case strings.HasPrefix(path, "/api/plugins"):
		if method != http.MethodGet {
			return "plugin_mutate", analytics.FeaturePlugin, true
		}
	case strings.HasPrefix(path, "/api/channels"):
		if method != http.MethodGet {
			return "channel_mutate", analytics.FeatureChannel, true
		}
	case strings.HasPrefix(path, "/api/shared-conversations") && method == http.MethodPost:
		return "shared_send", analytics.FeatureNativeResume, true
	case path == "/api/remote" && method == http.MethodPost:
		return "remote_manage", analytics.FeatureRemote, true
	case strings.HasPrefix(path, "/api/settings/") && method == http.MethodPut && path != "/api/settings/analytics":
		return "settings_update", "", true
	}
	return "", "", false
}
