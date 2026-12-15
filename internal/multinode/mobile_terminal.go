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

	p "lever/internal/remoteproto"
)

type MobileTerminal struct{ loopbackSession }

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
	m.stop = func() { cancel(); _ = listener.Close(); _ = server.Close() }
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
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	host, token := ln.Addr().String(), p.Token()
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
	query := values.Encode()
	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	claimed := false
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		valid := !claimed && r.Method == "GET" && r.URL.Path == "/terminal" && r.Host == host && r.Header.Get("Origin") == "" && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") && subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("token")), []byte(token)) == 1 && dir.node(args.Node) == n
		if valid {
			claimed = true
		}
		mu.Unlock()
		if !valid {
			http.Error(w, "invalid terminal handshake", 403)
			return
		}
		r.URL.RawQuery = query
		defer m.CloseHost(host)
		p.ProxyPeer(w, r, route, func(out *http.Request) (*http.Response, error) {
			return n.Open(out.Context(), "GET", "/"+route+"?"+query, nil, out.Header)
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
	return "ws://" + host + "/terminal?token=" + token, nil
}
