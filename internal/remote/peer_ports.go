package remote

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/coder/websocket"
	"lever/internal/app"
	"lever/internal/device"
	p "lever/internal/remoteproto"
	"lever/internal/workspace"
)

func clearPeerSocketDeadlines(w http.ResponseWriter) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
}

func (q *peerRequest) isPortAdmin() bool {
	return q.policy.level == p.AccessAdmin
}

func (q *peerRequest) listPorts(_ http.ResponseWriter, r *http.Request) (any, error) {
	return q.host.App.DiscoverPortsForAccess(r.Context(), q.isPortAdmin())
}

func (q *peerRequest) probePort(_ http.ResponseWriter, r *http.Request) (any, error) {
	port, err := strconv.Atoi(r.PathValue("port"))
	if err != nil || port < 1 || port > 65535 {
		return nil, &app.Error{Status: 400, Message: "Invalid port number"}
	}
	decision := q.host.App.AuthorizePortAccess(r.Context(), q.isPortAdmin(), port, app.PortAccessProbe)
	if !decision.Allowed {
		return nil, &app.Error{Status: 403, Message: decision.Reason}
	}
	return device.ProbeHTTPPortHint(r.Context(), port, decision.ConnectHost), nil
}

func (q *peerRequest) connectPort(w http.ResponseWriter, r *http.Request) (any, error) {
	if r.Header.Get("Origin") != "" {
		return nil, os.ErrPermission
	}
	port, err := strconv.Atoi(r.PathValue("port"))
	if err != nil || port < 1 || port > 65535 {
		return nil, &app.Error{Status: 400, Message: "Invalid port number"}
	}
	admin := q.isPortAdmin()
	// Unified security gate: internal ports are always blocked; sensitive
	// daemons require explicit exposure; AccessWorkspace peers are scoped to
	// workspace/launch/exposed ports; AccessAdmin retains full dev server access.
	decision := q.host.App.AuthorizePortAccess(r.Context(), admin, port, app.PortAccessTunnel)
	if !decision.Allowed {
		return nil, &app.Error{Status: 403, Message: decision.Reason}
	}
	clearPeerSocketDeadlines(w)
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
		Subprotocols:       []string{device.PortTunnelSubprotocolSMUX, device.PortTunnelSubprotocolBinary},
	})
	if err != nil {
		return nil, nil
	}
	defer ws.CloseNow()
	if ws.Subprotocol() == device.PortTunnelSubprotocolSMUX {
		recheck := func(ctx context.Context) (string, bool) {
			d := q.host.App.AuthorizePortAccess(ctx, admin, port, app.PortAccessTunnel)
			return d.ConnectHost, d.Allowed
		}
		if err := device.ServeSMUXPortTunnel(r.Context(), ws, port, decision.ConnectHost, recheck); err == nil {
			_ = ws.Close(websocket.StatusNormalClosure, "")
		}
		return nil, nil
	}
	if err := device.BridgeWebSocketToLoopbackHost(r.Context(), ws, port, decision.ConnectHost); err == nil {
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}
	return nil, nil
}

func (q *peerRequest) screenShareStatus(_ http.ResponseWriter, r *http.Request) (any, error) {
	return q.host.App.ScreenShareStatus(r.Context())
}

func (q *peerRequest) connectPreview(w http.ResponseWriter, r *http.Request) (any, error) {
	if r.Header.Get("Origin") != "" {
		return nil, os.ErrPermission
	}
	qParams := r.URL.Query()
	initialURL := qParams.Get("url")
	width, _ := strconv.Atoi(qParams.Get("width"))
	height, _ := strconv.Atoi(qParams.Get("height"))
	admin := q.isPortAdmin()
	clearPeerSocketDeadlines(w)
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return nil, nil
	}
	defer ws.CloseNow()
	_ = workspace.ServeRemotePreviewWithOptions(r.Context(), ws, initialURL, width, height, workspace.PreviewOptions{
		BlockedPorts: q.host.App.InternalPorts(),
		AuthorizePort: func(ctx context.Context, port int) (string, bool, string) {
			d := q.host.App.AuthorizePortAccess(ctx, admin, port, app.PortAccessPreview)
			return d.ConnectHost, d.Allowed, d.Reason
		},
	})
	return nil, nil
}
