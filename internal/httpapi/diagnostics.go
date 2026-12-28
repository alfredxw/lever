package httpapi

import (
	"net/http"
	"strconv"
)

func (s *Server) diagnosticsRoutes(mux *http.ServeMux) {
	a := s.App
	mux.HandleFunc("GET /api/diagnostics/footprints", func(w http.ResponseWriter, r *http.Request) {
		limit := 200
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
				limit = parsed
			}
		}
		respond(w, a.DiagnosticFootprints(limit), nil)
	})
	mux.HandleFunc("POST /api/diagnostics/footprints/clear", func(w http.ResponseWriter, _ *http.Request) {
		if err := a.ClearDiagnosticFootprints(); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, map[string]bool{"ok": true}, nil)
	})
}
