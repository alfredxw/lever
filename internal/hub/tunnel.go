package hub

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/quic-go/quic-go"
	p "lever/internal/remoteproto"
	"lever/internal/tunnelmux"
)

// tunnel handles the unified SMUX-over-WebSocket Host tunnel (/ws/tunnel).
// Stream #1 carries lightweight JSON control frames (node, live_runs, presence,
// read/clear push); all subsequent streams carry HTTP /peer/v1/* traffic.
func (h *Hub) tunnel(w http.ResponseWriter, r *http.Request, a principal) error {
	if a.device == "" || r.Header.Get("Origin") != "" {
		return denied
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return nil
	}
	defer ws.CloseNow()
	conn := websocket.NetConn(r.Context(), ws, websocket.MessageBinary)
	session, err := tunnelmux.NewSMUXClient(conn)
	if err != nil {
		return nil
	}
	defer session.Close()
	ctrlStream, err := session.OpenStream(r.Context())
	if err != nil {
		return nil
	}
	ctrl := tunnelmux.NewControlConn(ctrlStream)
	h.serveLink(r.Context(), a, session, ctrl)
	return nil
}

// ServeQUIC accepts UDP QUIC reverse tunnels (connection-migrating primary
// transport for Hosts when UDP is reachable; Hosts fall back to /ws/tunnel).
func (h *Hub) ServeQUIC(ctx context.Context, addr string, tlsCfg *tls.Config) error {
	ln, err := tunnelmux.ListenQUIC(addr, tlsCfg)
	if err != nil {
		return err
	}
	defer ln.Close()
	if udpAddr, ok := ln.Addr().(*net.UDPAddr); ok && udpAddr.Port > 0 {
		h.SetQUICPort(udpAddr.Port)
		defer h.SetQUICPort(0)
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go h.handleQUICConn(ctx, conn)
	}
}

func (h *Hub) handleQUICConn(parent context.Context, conn *quic.Conn) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("QUIC tunnel panic", "remote", conn.RemoteAddr().String(), "panic", r)
		}
	}()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	session := tunnelmux.NewQUICSession(conn)
	defer session.Close()

	authTimer := time.AfterFunc(10*time.Second, func() { _ = session.Close() })
	st, err := session.Accept()
	authTimer.Stop()
	if err != nil {
		return
	}
	ctrl := tunnelmux.NewControlConn(st)
	_ = ctrl.SetReadDeadline(time.Now().Add(10 * time.Second))
	var hs p.QUICAuthHandshake
	if err := ctrl.ReadFrame(&hs); err != nil {
		return
	}
	_ = ctrl.SetReadDeadline(time.Time{})

	reject := func(reply p.QUICAuthReply) {
		_ = ctrl.WriteFrame(reply)
		_ = ctrl.Close()
		// Half-close write side and wait briefly for peer FIN so QUIC
		// CONNECTION_CLOSE does not race ahead of the auth-rejection frame.
		_ = st.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
		var drain [1]byte
		_, _ = st.Read(drain[:])
	}

	if hs.Path != "/ws/tunnel" || hs.Headers.Get("Origin") != "" {
		reject(p.QUICAuthReply{OK: false, Status: http.StatusForbidden, Error: "access denied"})
		return
	}
	req := (&http.Request{
		Method:     http.MethodGet,
		URL:        &url.URL{Path: "/ws/tunnel"},
		Header:     hs.Headers,
		Body:       http.NoBody,
		RemoteAddr: conn.RemoteAddr().String(),
	}).WithContext(ctx)
	a, err := h.authenticateDevice(req, nil)
	if err != nil || a.device == "" {
		reply := p.QUICAuthReply{OK: false, Status: http.StatusUnauthorized, Error: "unauthorized"}
		var rp revokedProblem
		var pr problem
		switch {
		case errors.As(err, &rp):
			reply.Status = rp.code
			reply.Revoked = true
			reply.Error = rp.message
		case errors.As(err, &pr):
			reply.Status = pr.code
			reply.Error = pr.message
		case err == nil && a.device == "":
			reply.Status = http.StatusForbidden
			reply.Error = "access denied"
		}
		reject(reply)
		return
	}
	if err := ctrl.WriteFrame(p.QUICAuthReply{OK: true}); err != nil {
		return
	}
	h.serveLink(ctx, a, session, ctrl)
}

func (h *Hub) peer(w http.ResponseWriter, r *http.Request, a principal) error {
	id := r.PathValue("node")
	space := r.PathValue("space")
	if space == "" {
		space = a.space
	}
	var raw string
	var draining bool
	// Browser sessions may belong to multiple spaces. Resolve only a personal
	// executor owned by this account, and bind device credentials to their space.
	err := h.rdb().QueryRowContext(r.Context(), `SELECT d.space_id,d.node,d.draining FROM devices d JOIN spaces s ON s.id=d.space_id
		JOIN memberships m ON m.space_id=s.id AND m.user_id=d.user_id
		WHERE d.id=? AND d.user_id=? AND s.kind='personal' AND d.revoked=0 AND d.role IN ('workstation','executor')
		AND (?='' OR d.space_id=?)`, id, a.user, space, space).Scan(&space, &raw, &draining)
	if err != nil {
		return err
	}
	k := deviceKey{space, id}
	route := r.PathValue("route")
	streaming := route == "events" || r.Header.Get("Upgrade") != ""
	longRunning := !streaming && isLongRunningPeerRoute(route, r.URL.RawQuery)
	h.mu.Lock()
	var session tunnelmux.Session
	var transport *http.Transport
	if l := h.links[k]; l != nil {
		session = l.session
		if !streaming {
			transport = l.pooledTransport(longRunning)
		}
	}
	h.mu.Unlock()
	var n p.NodeDescriptor
	if json.Unmarshal([]byte(raw), &n) != nil || !n.Supports(p.FeaturePeer) {
		return problem{426, "target device needs a Lever upgrade"}
	}
	if session == nil {
		return problem{503, "target device is offline"}
	}
	if transport == nil {
		headerTimeout := 30 * time.Second
		if streaming {
			headerTimeout = 0
		} else if longRunning {
			headerTimeout = 100 * time.Second
		}
		transport = ownerTransportWithTimeout(session, headerTimeout)
		defer transport.CloseIdleConnections()
	}
	// Cut long-lived responses when their source session or device is revoked.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	if streaming {
		go h.watchPeerIdentity(ctx, cancel, a)
	}
	p.ProxyPeerWithOptions(w, r.WithContext(ctx), route, func(out *http.Request) (*http.Response, error) {
		out.Header.Set("X-Lever-Actor-User", a.user)
		out.Header.Set("X-Lever-Actor-Node", a.device)
		if draining {
			out.Header.Set("X-Lever-Draining", "1")
		}
		return transport.RoundTrip(out)
	}, p.PeerProxyOptions{
		OnHTMLPreviewRedirect: func(peerPrefix, escapedAsset string) (string, bool) {
			return h.issuePreviewURL(r, a, space, id, peerPrefix, escapedAsset)
		},
	})
	return nil
}

func isLongRunningPeerRoute(route, rawQuery string) bool {
	if rawQuery == "" {
		return false
	}
	if !strings.HasSuffix(route, "/composer") && !strings.HasSuffix(route, "/models") {
		return false
	}
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return false
	}
	ref := q.Get("refresh")
	return ref == "true" || ref == "1"
}

func (h *Hub) watchPeerIdentity(ctx context.Context, cancel context.CancelFunc, a principal) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	check := func() bool {
		var one int
		var err error
		if a.session != "" {
			err = h.rdb().QueryRowContext(ctx, "SELECT 1 FROM sessions WHERE id=? AND expires>?", a.session, time.Now().Unix()).Scan(&one)
		} else {
			err = h.rdb().QueryRowContext(ctx, "SELECT 1 FROM devices WHERE token=? AND revoked=0", a.token).Scan(&one)
		}
		return err == nil
	}
	for {
		authWake := h.watchAuth()
		select {
		case <-ctx.Done():
			return
		case <-authWake:
			if !check() {
				cancel()
				return
			}
		case <-ticker.C:
			if !check() {
				cancel()
				return
			}
		}
	}
}
