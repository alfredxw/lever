package multinode

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"

	"github.com/coder/websocket"
	"lever/internal/device"
	p "lever/internal/remoteproto"
)

type PortForwardInfo struct {
	ID         string `json:"id"`
	NodeID     string `json:"nodeId"`
	RemotePort int    `json:"remotePort"`
	LocalPort  int    `json:"localPort"`
	URL        string `json:"url"`
}

type activePortForward struct {
	info     PortForwardInfo
	listener net.Listener
	cancel   context.CancelFunc
	mux      *device.PortMuxClient
}

// MobilePortForwarder exposes remote node localhost ports on mobile loopback
// (127.0.0.1:<ephemeral>) by multiplexing accepted TCP streams over an
// authenticated peer/Hub WebSocket endpoint /ports/{port}/connect (SMUX with
// automatic fallback to single-stream binary mode for legacy hosts).
type MobilePortForwarder struct {
	mu      sync.Mutex
	entries map[string]*activePortForward
}

func (m *MobilePortForwarder) Start(dir *MobileDirectory, nodeID string, remotePort int) (PortForwardInfo, error) {
	if remotePort < 1 || remotePort > 65535 {
		return PortForwardInfo{}, errors.New("无效的端口号")
	}
	n := dir.node(nodeID)
	if n == nil {
		return PortForwardInfo{}, errors.New("设备未配对")
	}
	st := n.Status()
	if !st.Online {
		return PortForwardInfo{}, errors.New("设备离线")
	}
	if !st.AccessLevel.Allows(p.AccessWorkspace) {
		return PortForwardInfo{}, errors.New("端口转发需要工作区访问权限")
	}

	m.mu.Lock()
	if m.entries == nil {
		m.entries = map[string]*activePortForward{}
	}
	// Reuse existing forward for the same (nodeID, remotePort) pair.
	for _, e := range m.entries {
		if e.info.NodeID == nodeID && e.info.RemotePort == remotePort {
			info := e.info
			m.mu.Unlock()
			return info, nil
		}
	}
	m.mu.Unlock()

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return PortForwardInfo{}, err
	}
	localPort := ln.Addr().(*net.TCPAddr).Port
	id := p.NewID()
	info := PortForwardInfo{
		ID:         id,
		NodeID:     nodeID,
		RemotePort: remotePort,
		LocalPort:  localPort,
		URL:        fmt.Sprintf("http://127.0.0.1:%d", localPort),
	}
	ctx, cancel := context.WithCancel(context.Background())
	routePath := "/ports/" + strconv.Itoa(remotePort) + "/connect"
	mux := device.NewPortMuxClient(ctx, func(dialCtx context.Context, subprotocols []string) (*websocket.Conn, error) {
		node := dir.node(nodeID)
		if node == nil {
			return nil, errors.New("设备未配对")
		}
		ws, _, err := websocket.Dial(dialCtx, "ws://peer"+routePath, &websocket.DialOptions{
			Subprotocols: subprotocols,
			HTTPClient: &http.Client{
				Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
					return node.Open(r.Context(), r.Method, routePath, nil, r.Header)
				}),
			},
		})
		return ws, err
	})
	entry := &activePortForward{info: info, listener: ln, cancel: cancel, mux: mux}

	m.mu.Lock()
	for _, e := range m.entries {
		if e.info.NodeID == nodeID && e.info.RemotePort == remotePort {
			info := e.info
			m.mu.Unlock()
			cancel()
			mux.Close()
			_ = ln.Close()
			return info, nil
		}
	}
	m.entries[id] = entry
	m.mu.Unlock()

	go m.acceptLoop(ctx, entry)
	return info, nil
}

func (m *MobilePortForwarder) Stop(id string) {
	m.mu.Lock()
	entry := m.entries[id]
	delete(m.entries, id)
	m.mu.Unlock()
	if entry != nil {
		entry.cancel()
		entry.mux.Close()
		_ = entry.listener.Close()
	}
}

// StopNode closes all active port forwards targeting nodeID (for example when
// a paired device is detached or revoked).
func (m *MobilePortForwarder) StopNode(nodeID string) {
	if nodeID == "" {
		return
	}
	m.mu.Lock()
	var stopped []*activePortForward
	for id, e := range m.entries {
		if e.info.NodeID == nodeID {
			stopped = append(stopped, e)
			delete(m.entries, id)
		}
	}
	m.mu.Unlock()
	for _, e := range stopped {
		e.cancel()
		e.mux.Close()
		_ = e.listener.Close()
	}
}

func (m *MobilePortForwarder) List() []PortForwardInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]PortForwardInfo, 0, len(m.entries))
	for _, e := range m.entries {
		out = append(out, e.info)
	}
	return out
}

func (m *MobilePortForwarder) CloseAll() {
	m.mu.Lock()
	all := m.entries
	m.entries = nil
	m.mu.Unlock()
	for _, e := range all {
		e.cancel()
		e.mux.Close()
		_ = e.listener.Close()
	}
}

func (m *MobilePortForwarder) acceptLoop(ctx context.Context, entry *activePortForward) {
	defer entry.listener.Close()
	defer entry.mux.Close()
	for {
		conn, err := entry.listener.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			stream, err := entry.mux.OpenStream(ctx)
			if err != nil {
				return
			}
			defer stream.Close()
			device.RelayBidirectionalConn(ctx, c, stream)
		}(conn)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
