package httpapi

import (
	"net/http"

	"github.com/coder/websocket"
	"lever/internal/app"
)

func (s *Server) browserLiveRoutes(mux *http.ServeMux) {
	a := s.App
	mux.HandleFunc("GET /api/browser/status", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.BrowserLiveStatus(r.Context(), r.URL.Query().Get("sessionId")), nil)
	})
	mux.HandleFunc("POST /api/browser/sessions/ensure", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			SessionID string `json:"sessionId"`
		}
		if r.ContentLength != 0 {
			if err := read(w, r, &in); err != nil {
				respond(w, nil, err)
				return
			}
		}
		v, err := a.EnsureBrowserSession(r.Context(), in.SessionID)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/browser/screenshot", func(w http.ResponseWriter, r *http.Request) {
		pngBytes, err := a.CaptureBrowserScreenshot(r.Context(), r.URL.Query().Get("sessionId"))
		if err != nil {
			respond(w, nil, err)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(pngBytes)
	})
	mux.HandleFunc("GET /api/browser/stream", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		opts := app.BrowserStreamOptions{
			SessionID: q.Get("sessionId"),
			TabID:     q.Get("tabId"),
			Ensure:    q.Get("ensure") == "1" || q.Get("ensure") == "true",
		}
		clearSocketDeadlines(w)
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		if err := a.ServeBrowserLiveStream(r.Context(), ws, opts); err == nil {
			_ = ws.Close(websocket.StatusNormalClosure, "")
		}
	})
}
