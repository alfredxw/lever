package multinode

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"lever/internal/device"
	p "lever/internal/remoteproto"
)

type MobileTerminal struct{ loopbackSession }
type MobileScreen struct{ loopbackSession }
type MobileBrowser struct{ loopbackSession }

type loopbackSession struct {
	mu   sync.Mutex
	stop func()
	host string
}

func (m *loopbackSession) Close() { m.closeHost("") }

// CloseHost accepts the loopback authority from a dismissed native view. A
// delayed dismissal of an old presentation must not close its replacement.
func (m *loopbackSession) CloseHost(host string) {
	if host != "" {
		m.closeHost(host)
	}
}

func (m *loopbackSession) closeHost(host string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stop != nil && (host == "" || host == m.host) {
		m.stop()
		m.stop = nil
		m.host = ""
	}
}

func (m *loopbackSession) serve(host string, listener net.Listener, server *http.Server, cancel context.CancelFunc) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stop != nil {
		m.stop()
	}
	m.host = host
	unregister := device.RegisterInternalAddr(listener.Addr())
	m.stop = func() { cancel(); _ = listener.Close(); _ = server.Close(); unregister() }
	go func() { _ = server.Serve(listener) }()
}

type TerminalRequest struct {
	Node       string `json:"node"`
	Agent      string `json:"agent"`
	SessionID  string `json:"sessionId"`
	TerminalID string `json:"terminalId"`
	Root       string `json:"root,omitempty"`
	Cols       int    `json:"cols"`
	Rows       int    `json:"rows"`
	Start      *bool  `json:"start,omitempty"`
	Mode       string `json:"mode,omitempty"`
	ClientID   string `json:"clientId,omitempty"`
	ClientType string `json:"clientType,omitempty"`
	AfterSeq   int64  `json:"afterSeq,omitempty"`
	Generation string `json:"generation,omitempty"`
	Proto      int    `json:"proto,omitempty"`
}

func validMobileTerminalID(id string) bool {
	if id == "" || len(id) > 128 || strings.Contains(id, "..") {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == ':' || c == '.' {
			continue
		}
		return false
	}
	return true
}

// Open binds the native WebSocket handshake to one paired owner and PTY.
// ProxyPeer forwards only the existing signed terminal route and its upgrade headers.
func (m *MobileTerminal) Open(dir *MobileDirectory, args TerminalRequest) (string, error) {
	n := dir.node(args.Node)
	if n == nil {
		return "", errors.New("设备未配对")
	}
	st := n.Status()
	if !st.Online {
		return "", errors.New("设备离线")
	}
	if !st.Supports(p.FeatureTerminal) {
		return "", errors.New("请升级电脑端 Lever 以使用终端")
	}
	if !st.AccessLevel.Allows(p.AccessAdmin) || st.ReadOnlyFS || st.Draining {
		return "", errors.New("终端需要可写的管理员权限")
	}
	if !validMobileTerminalID(args.TerminalID) || args.Agent == "" || strings.ContainsAny(args.Agent, "/?#%\\") || strings.Contains(args.Agent, "..") {
		return "", errors.New("无效的终端参数")
	}
	route := "agents/" + args.Agent + "/terminal"
	start := "1"
	if args.Start != nil && !*args.Start {
		start = "0"
	}
	clientType := args.ClientType
	if clientType == "" {
		clientType = "mobile"
	}
	values := url.Values{
		"start":      {start},
		"sessionId":  {args.SessionID},
		"root":       {args.Root},
		"terminalId": {args.TerminalID},
		"cols":       {strconv.Itoa(args.Cols)},
		"rows":       {strconv.Itoa(args.Rows)},
		"clientType": {clientType},
	}
	if args.Mode == "observe" || args.Mode == "control" {
		values.Set("mode", args.Mode)
	}
	if args.ClientID != "" {
		values.Set("clientId", args.ClientID)
	}
	if args.AfterSeq > 0 {
		values.Set("afterSeq", strconv.FormatInt(args.AfterSeq, 10))
	}
	if args.Generation != "" {
		values.Set("generation", args.Generation)
	}
	if args.Proto > 0 && (args.Proto < 3 || st.Supports(p.FeatureTerminalV3)) {
		values.Set("proto", strconv.Itoa(args.Proto))
	}
	return m.openPeerSocket(dir, n, args.Node, "/terminal", route, values.Encode())
}

// Open only accepts the in-app screen client. A separate listener prevents
// dismissing a terminal from closing a desktop session (or the reverse).
func (m *MobileScreen) Open(dir *MobileDirectory, nodeID string) (string, error) {
	n := dir.node(nodeID)
	if !canOpenDesktop(n, nodeID, true) || n.Status().Platform != "darwin" {
		return "", errors.New("system desktop unavailable")
	}
	return m.openPeerSocket(dir, n, nodeID, "/screen", "remote-desktop/system", "")
}

// OpenStream transports only the existing desktop lease. View-only
// controllers can receive pictures, but can never open the login tunnel.
func (m *MobileScreen) OpenStream(dir *MobileDirectory, nodeID string) (string, error) {
	n := dir.node(nodeID)
	if !canOpenDesktop(n, nodeID, false) {
		return "", errors.New("desktop unavailable")
	}
	return m.openPeerSocket(dir, n, nodeID, "/desktop", "remote-desktop/stream", "")
}

type BrowserStreamRequest struct {
	Node      string `json:"node"`
	SessionID string `json:"sessionId,omitempty"`
	TabID     string `json:"tabId,omitempty"`
	Ensure    bool   `json:"ensure,omitempty"`
}

func canOpenBrowser(n *Node, nodeID string) bool {
	if n == nil || nodeID == "" {
		return false
	}
	st := n.Status()
	return st.Online && !st.Revoked && !st.Draining && !st.ReadOnlyFS &&
		st.AccessLevel.Allows(p.AccessAdmin) && st.Supports(p.FeatureRemoteBrowser)
}

// Open binds a one-time loopback WebSocket on the mobile device to the paired
// admin host's live browser stream endpoint.
func (m *MobileBrowser) Open(dir *MobileDirectory, args BrowserStreamRequest) (string, error) {
	n := dir.node(args.Node)
	if n == nil {
		return "", errors.New("设备未配对")
	}
	st := n.Status()
	if !st.Online {
		return "", errors.New("设备离线")
	}
	if !st.Supports(p.FeatureRemoteBrowser) {
		return "", errors.New("请升级电脑端 Lever 以使用远程浏览器")
	}
	if st.Revoked || !st.AccessLevel.Allows(p.AccessAdmin) || st.ReadOnlyFS || st.Draining {
		return "", errors.New("远程浏览器需要可写的管理员权限")
	}
	values := url.Values{}
	if s := strings.TrimSpace(args.SessionID); s != "" {
		values.Set("sessionId", s)
	}
	if tab := strings.TrimSpace(args.TabID); tab != "" {
		values.Set("tabId", tab)
	}
	if args.Ensure {
		values.Set("ensure", "1")
	}
	return m.openPeerSocket(dir, n, args.Node, "/browser", "browser/stream", values.Encode())
}

func (m *loopbackSession) openPeerSocket(dir *MobileDirectory, n *Node, nodeID, path, route, query string) (string, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	host, token := ln.Addr().String(), p.Token()
	origin := ""
	if path == "/screen" {
		origin = "http://" + host
	} else if path == "/desktop" {
		origin = "http://127.0.0.1"
	}
	target := "/" + route
	if query != "" {
		target += "?" + query
	}
	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	claimed := false
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		valid := !claimed && r.Method == "GET" && r.URL.Path == path && r.Host == host && r.Header.Get("Origin") == origin &&
			strings.EqualFold(r.Header.Get("Upgrade"), "websocket") &&
			subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("token")), []byte(token)) == 1 && dir.node(nodeID) == n &&
			(path == "/terminal" || (path == "/browser" && canOpenBrowser(n, nodeID)) || canOpenDesktop(n, nodeID, path == "/screen"))
		if valid {
			claimed = true
		}
		mu.Unlock()
		if !valid {
			http.Error(w, "invalid session handshake", 403)
			return
		}
		r.URL.RawQuery = query
		defer m.CloseHost(host)
		p.ProxyPeer(w, r, route, func(out *http.Request) (*http.Response, error) {
			return n.Open(out.Context(), "GET", target, nil, out.Header)
		})
	})
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 16 << 10, BaseContext: func(net.Listener) context.Context { return ctx }}
	m.serve(host, ln, server, cancel)
	time.AfterFunc(30*time.Second, func() {
		mu.Lock()
		defer mu.Unlock()
		if !claimed {
			claimed = true
			m.CloseHost(host)
		}
	})
	return "ws://" + host + path + "?token=" + token, nil
}
