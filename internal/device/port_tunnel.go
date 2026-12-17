package device

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"lever/internal/tunnelmux"
)

const (
	// PortTunnelSubprotocolSMUX negotiates a multiplexed SMUX session over a
	// single binary WebSocket so multiple forwarded TCP connections share one
	// authenticated tunnel.
	PortTunnelSubprotocolSMUX = "lever-port-smux-v1"
	// PortTunnelSubprotocolBinary is the single-stream raw TCP-over-WebSocket
	// protocol kept for legacy clients and browser noVNC connections.
	PortTunnelSubprotocolBinary = "binary"

	halfCloseDrainTimeout = 5 * time.Second
)

// VNCProbe describes whether a loopback TCP port serves an RFB (VNC) greeting.
type VNCProbe struct {
	Listening bool
	Banner    string
}

// DialLoopback dials a literal loopback address (127.0.0.1 or ::1) for port,
// trying preferredHost first and falling back to the alternate IP family so
// both IPv4 and IPv6-only dev servers work reliably.
func DialLoopback(ctx context.Context, port int, preferredHost string) (net.Conn, string, error) {
	if port < 1 || port > 65535 {
		return nil, "", fmt.Errorf("invalid loopback port %d", port)
	}
	candidates := LoopbackCandidates(preferredHost)
	var lastErr error
	for i, host := range candidates {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		timeout := 2 * time.Second
		if i == len(candidates)-1 {
			timeout = 4 * time.Second
		}
		dCtx, cancel := context.WithTimeout(ctx, timeout)
		conn, err := (&net.Dialer{Timeout: timeout}).DialContext(dCtx, "tcp", LoopbackHostPort(host, port))
		cancel()
		if err == nil {
			return conn, host, nil
		}
		lastErr = err
	}
	return nil, "", lastErr
}

// ResolveListeningLoopbackHost performs a fast dual-stack TCP connect probe
// (no HTTP payload) and returns which literal loopback host ("127.0.0.1" or
// "::1") accepts connections on port.
func ResolveListeningLoopbackHost(ctx context.Context, port int, preferredHost string) (string, bool) {
	if port < 1 || port > 65535 {
		return "", false
	}
	for _, host := range LoopbackCandidates(preferredHost) {
		pCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
		conn, err := (&net.Dialer{Timeout: 400 * time.Millisecond}).DialContext(pCtx, "tcp", LoopbackHostPort(host, port))
		cancel()
		if err == nil {
			_ = conn.Close()
			return host, true
		}
	}
	return "", false
}

// ProbeVNCPort dials loopback:<port> (IPv4 and IPv6) briefly and reads the
// initial RFB version banner (e.g. "RFB 003.889" for macOS Screen Sharing).
func ProbeVNCPort(ctx context.Context, port int) VNCProbe {
	if port < 1 || port > 65535 {
		return VNCProbe{}
	}
	pCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	conn, _, err := DialLoopback(pCtx, port, "")
	if err != nil {
		return VNCProbe{}
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 32)
	n, err := conn.Read(buf)
	if n == 0 && err != nil {
		return VNCProbe{}
	}
	line, _, _ := strings.Cut(string(buf[:n]), "\n")
	line = strings.TrimRight(line, "\r\n ")
	if !strings.HasPrefix(line, "RFB ") {
		return VNCProbe{}
	}
	var clean strings.Builder
	for _, r := range line {
		if r >= 0x20 && r <= 0x7e {
			clean.WriteRune(r)
		}
	}
	return VNCProbe{Listening: true, Banner: clean.String()}
}

// BridgeWebSocketToLoopback connects a WebSocket stream to a loopback TCP port
// (IPv4 or IPv6) and relays raw binary frames in both directions.
func BridgeWebSocketToLoopback(ctx context.Context, ws *websocket.Conn, port int) error {
	return BridgeWebSocketToLoopbackHost(ctx, ws, port, "")
}

// BridgeWebSocketToLoopbackHost is like BridgeWebSocketToLoopback with a
// preferred literal loopback host hint.
func BridgeWebSocketToLoopbackHost(ctx context.Context, ws *websocket.Conn, port int, preferredHost string) error {
	conn, _, err := DialLoopback(ctx, port, preferredHost)
	if err != nil {
		return err
	}
	defer conn.Close()

	// Allow large binary frames for dev bundles, SSH, and VNC updates.
	ws.SetReadLimit(16 << 20)

	cCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	wsDone := make(chan error, 1)
	tcpDone := make(chan error, 1)

	// WS -> TCP
	go func() {
		defer func() {
			if tc, ok := conn.(*net.TCPConn); ok {
				_ = tc.CloseWrite()
			}
		}()
		for {
			_, data, err := ws.Read(cCtx)
			if err != nil {
				wsDone <- err
				return
			}
			if len(data) == 0 {
				continue
			}
			if _, err := conn.Write(data); err != nil {
				wsDone <- err
				return
			}
		}
	}()

	// TCP -> WS
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				if wErr := ws.Write(cCtx, websocket.MessageBinary, buf[:n]); wErr != nil {
					tcpDone <- wErr
					return
				}
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					tcpDone <- nil
				} else {
					tcpDone <- err
				}
				return
			}
		}
	}()

	// Allow graceful half-close draining when one direction finishes cleanly
	// before tearing down the other direction.
	select {
	case <-cCtx.Done():
		return cCtx.Err()
	case err := <-tcpDone:
		if err != nil {
			cancel()
			return err
		}
		_ = ws.Close(websocket.StatusNormalClosure, "")
		select {
		case <-wsDone:
		case <-time.After(halfCloseDrainTimeout):
			cancel()
		case <-ctx.Done():
			cancel()
		}
		return nil
	case err := <-wsDone:
		if isCleanWSClose(err) {
			select {
			case tcpErr := <-tcpDone:
				return tcpErr
			case <-time.After(halfCloseDrainTimeout):
				cancel()
				return nil
			case <-ctx.Done():
				cancel()
				return ctx.Err()
			}
		}
		cancel()
		return err
	}
}

func isCleanWSClose(err error) bool {
	if err == nil || errors.Is(err, io.EOF) {
		return true
	}
	status := websocket.CloseStatus(err)
	return status == websocket.StatusNormalClosure || status == websocket.StatusGoingAway
}

// RelayBidirectionalConn pipes two net.Conn streams with TCP half-close
// support so request/response protocols do not truncate trailing response bytes.
func RelayBidirectionalConn(ctx context.Context, a, b net.Conn) {
	if a == nil || b == nil {
		return
	}
	cCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		<-cCtx.Done()
		_ = a.SetDeadline(time.Now())
		_ = b.SetDeadline(time.Now())
	}()

	copyHalf := func(dst, src net.Conn, done chan<- struct{}) {
		defer close(done)
		buf := make([]byte, 32*1024)
		_, _ = io.CopyBuffer(dst, src, buf)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
	}

	abDone := make(chan struct{})
	baDone := make(chan struct{})
	go copyHalf(b, a, abDone)
	go copyHalf(a, b, baDone)

	select {
	case <-abDone:
		select {
		case <-baDone:
		case <-time.After(halfCloseDrainTimeout):
		case <-ctx.Done():
		}
	case <-baDone:
		select {
		case <-abDone:
		case <-time.After(halfCloseDrainTimeout):
		case <-ctx.Done():
		}
	case <-ctx.Done():
	}
	cancel()
	_ = a.Close()
	_ = b.Close()
	<-abDone
	<-baDone
}

// ServeSMUXPortTunnel serves a multiplexed SMUX session over ws, dialing
// loopback:<port> for each accepted stream. authorize is called lazily (and
// re-checked periodically) so hot-restarting dev servers continue working
// while internal/unauthorized port takeovers close the session promptly.
func ServeSMUXPortTunnel(
	ctx context.Context,
	ws *websocket.Conn,
	port int,
	initialHost string,
	authorize func(context.Context) (connectHost string, ok bool),
) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid loopback port %d", port)
	}
	ws.SetReadLimit(16 << 20)
	wsConn := tunnelmux.WebSocketNetConn(ctx, ws)
	sess, err := tunnelmux.NewSMUXServer(wsConn)
	if err != nil {
		_ = wsConn.Close()
		return err
	}
	defer sess.Close()

	go func() {
		<-ctx.Done()
		_ = sess.Close()
	}()

	const recheckInterval = 5 * time.Second
	var (
		authMu      sync.Mutex
		cachedHost  = normalizeConnectHost(initialHost)
		lastChecked = time.Now()
	)

	resolveAllowedHost := func(reqCtx context.Context) (string, bool) {
		if IsInternalPort(port) {
			return "", false
		}
		authMu.Lock()
		host := cachedHost
		stale := authorize != nil && time.Since(lastChecked) >= recheckInterval
		authMu.Unlock()
		if !stale {
			return host, true
		}
		nextHost, ok := authorize(reqCtx)
		if !ok {
			return "", false
		}
		authMu.Lock()
		if nextHost != "" {
			cachedHost = normalizeConnectHost(nextHost)
		}
		host = cachedHost
		lastChecked = time.Now()
		authMu.Unlock()
		return host, true
	}

	var wg sync.WaitGroup
	defer wg.Wait()

	for {
		stream, err := sess.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return nil
		}
		wg.Add(1)
		go func(st net.Conn) {
			defer wg.Done()
			defer st.Close()
			connectHost, ok := resolveAllowedHost(ctx)
			if !ok {
				_ = sess.Close()
				return
			}
			targetConn, resolvedHost, err := DialLoopback(ctx, port, connectHost)
			if err != nil {
				return
			}
			defer targetConn.Close()
			if resolvedHost != "" {
				authMu.Lock()
				cachedHost = resolvedHost
				authMu.Unlock()
			}
			RelayBidirectionalConn(ctx, st, targetConn)
		}(stream)
	}
}

// PortMuxDialer dials a port-tunnel WebSocket proposing subprotocols.
type PortMuxDialer func(ctx context.Context, subprotocols []string) (*websocket.Conn, error)

// PortMuxClient multiplexes multiple local forwarded TCP connections over a
// single SMUX-over-WebSocket tunnel, transparently falling back to one-shot
// binary WebSockets when connected to a legacy host that does not negotiate
// PortTunnelSubprotocolSMUX.
type PortMuxClient struct {
	parentCtx context.Context
	dial      PortMuxDialer

	mu     sync.Mutex
	closed bool
	sess   tunnelmux.Session
}

// NewPortMuxClient constructs a reusable port-forwarding client bound to ctx.
func NewPortMuxClient(ctx context.Context, dial PortMuxDialer) *PortMuxClient {
	return &PortMuxClient{
		parentCtx: ctx,
		dial:      dial,
	}
}

// OpenStream returns a bidirectional stream to the remote loopback port.
// When the remote host supports SMUX, streams share one WebSocket session.
func (c *PortMuxClient) OpenStream(ctx context.Context) (net.Conn, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errors.New("port multiplexer closed")
	}
	sess := c.sess
	c.mu.Unlock()

	if sess != nil {
		if stream, err := sess.OpenStream(ctx); err == nil {
			return stream, nil
		}
		c.dropSession(sess)
	}

	ws, err := c.dial(ctx, []string{PortTunnelSubprotocolSMUX, PortTunnelSubprotocolBinary})
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(16 << 20)

	if ws.Subprotocol() != PortTunnelSubprotocolSMUX {
		// Legacy host negotiated "binary" or no subprotocol: serve this stream
		// directly over the single WebSocket without SMUX framing.
		return tunnelmux.WebSocketNetConn(ctx, ws), nil
	}

	wsConn := tunnelmux.WebSocketNetConn(c.parentCtx, ws)
	newSess, err := tunnelmux.NewSMUXClient(wsConn)
	if err != nil {
		_ = wsConn.Close()
		return nil, err
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = newSess.Close()
		return nil, errors.New("port multiplexer closed")
	}
	if c.sess != nil {
		// Another concurrent dial established a session first; reuse it.
		existing := c.sess
		c.mu.Unlock()
		_ = newSess.Close()
		return existing.OpenStream(ctx)
	}
	c.sess = newSess
	c.mu.Unlock()

	stream, err := newSess.OpenStream(ctx)
	if err != nil {
		c.dropSession(newSess)
		return nil, err
	}
	return stream, nil
}

func (c *PortMuxClient) dropSession(target tunnelmux.Session) {
	c.mu.Lock()
	if c.sess == target {
		c.sess = nil
	}
	c.mu.Unlock()
	if target != nil {
		_ = target.Close()
	}
}

// Close terminates any active multiplexed WebSocket session.
func (c *PortMuxClient) Close() {
	c.mu.Lock()
	c.closed = true
	sess := c.sess
	c.sess = nil
	c.mu.Unlock()
	if sess != nil {
		_ = sess.Close()
	}
}
