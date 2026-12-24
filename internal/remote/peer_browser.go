package remote

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"

	"github.com/coder/websocket"
	"lever/internal/app"
	"lever/internal/model"
)

func (q *peerRequest) browserStatus(_ http.ResponseWriter, r *http.Request) (any, error) {
	return q.host.App.BrowserLiveStatus(r.Context(), r.URL.Query().Get("sessionId")), nil
}

func (q *peerRequest) ensureBrowserSession(_ http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, &app.Error{Status: http.StatusForbidden, Message: "Device is read-only"}
	}
	var in struct {
		SessionID string `json:"sessionId"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 16<<10)).Decode(&in); err != nil {
			return nil, &app.Error{Status: http.StatusBadRequest, Message: "Invalid JSON body"}
		}
	}
	return q.host.App.EnsureBrowserSession(r.Context(), in.SessionID)
}

func (q *peerRequest) browserScreenshot(w http.ResponseWriter, r *http.Request) (any, error) {
	pngBytes, err := q.host.App.CaptureBrowserScreenshot(r.Context(), r.URL.Query().Get("sessionId"))
	if err != nil {
		return nil, err
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(pngBytes)
	return nil, nil
}

func (q *peerRequest) browserStream(w http.ResponseWriter, r *http.Request) (any, error) {
	if r.Header.Get("Origin") != "" {
		return nil, os.ErrPermission
	}
	if q.policy.readOnly {
		return nil, &app.Error{Status: http.StatusForbidden, Message: "Device is read-only"}
	}
	qp := r.URL.Query()
	opts := app.BrowserStreamOptions{
		SessionID: strings.TrimSpace(qp.Get("sessionId")),
		TabID:     strings.TrimSpace(qp.Get("tabId")),
		Ensure:    qp.Get("ensure") == "1" || qp.Get("ensure") == "true",
	}
	clearPeerSocketDeadlines(w)
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return nil, nil
	}
	defer ws.CloseNow()
	if err := q.host.App.ServeBrowserLiveStream(r.Context(), ws, opts); err == nil {
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}
	return nil, nil
}

func (q *peerRequest) setBrowserCLI(_ http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, &app.Error{Status: http.StatusForbidden, Message: "Device is read-only"}
	}
	var in model.BrowserCLI
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 64<<10)).Decode(&in); err != nil {
		return nil, &app.Error{Status: http.StatusBadRequest, Message: "Invalid JSON body"}
	}
	return q.host.App.SetBrowserCLI(r.Context(), in)
}

func (q *peerRequest) setBrowserToken(_ http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, &app.Error{Status: http.StatusForbidden, Message: "Device is read-only"}
	}
	var in struct {
		Token *string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 20<<10)).Decode(&in); err != nil {
		return nil, &app.Error{Status: http.StatusBadRequest, Message: "Invalid JSON body"}
	}
	if in.Token == nil {
		return nil, &app.Error{Status: http.StatusBadRequest, Message: "token is required"}
	}
	err := q.host.App.SetBrowserToken(*in.Token)
	return map[string]bool{"saved": err == nil && *in.Token != ""}, err
}

func (q *peerRequest) openChromeBrowser(_ http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, &app.Error{Status: http.StatusForbidden, Message: "Device is read-only"}
	}
	return map[string]bool{"opened": true}, q.host.App.OpenChromeBrowser(r.Context())
}

func (q *peerRequest) egoLiteSetupStatus(_ http.ResponseWriter, _ *http.Request) (any, error) {
	return q.host.App.EgoLiteSetup(), nil
}

func (q *peerRequest) runEgoLiteSetup(_ http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, &app.Error{Status: http.StatusForbidden, Message: "Device is read-only"}
	}
	var in struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 16<<10)).Decode(&in); err != nil {
		return nil, &app.Error{Status: http.StatusBadRequest, Message: "Invalid JSON body"}
	}
	return q.host.App.SetupEgoLite(r.Context(), in.Action)
}
