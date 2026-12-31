package tunnelmux

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/quic-go/quic-go"
	"github.com/xtaci/smux"
)

const (
	maxControlFrame = 4 << 20
)

// Session is a multiplexed bidirectional stream transport shared by both
// SMUX-over-WebSocket (HTTPS/443 fallback) and QUIC (UDP connection-migrating
// primary transport). It implements net.Listener so net/http.Server can serve
// peer API requests directly over accepted streams.
type Session interface {
	net.Listener
	OpenStream(ctx context.Context) (net.Conn, error)
	CloseChan() <-chan struct{}
	Transport() string
}

// --- SMUX (over coder/websocket.NetConn) ---

func smuxConfig() *smux.Config {
	cfg := smux.DefaultConfig()
	cfg.Version = 2
	cfg.KeepAliveInterval = 10 * time.Second
	cfg.KeepAliveTimeout = 30 * time.Second
	cfg.MaxReceiveBuffer = 16 << 20
	cfg.MaxStreamBuffer = 2 << 20
	return cfg
}

type fastCloseWSConn struct {
	net.Conn
	ws     *websocket.Conn
	cancel context.CancelFunc
	once   sync.Once
	err    error
}

// WebSocketNetConn adapts a binary WebSocket into a net.Conn whose Close aborts
// the underlying socket via CloseNow rather than blocking up to 10s on an RFC 6455
// close handshake over an already-stalled tunnel.
func WebSocketNetConn(ctx context.Context, ws *websocket.Conn) net.Conn {
	connCtx, cancel := context.WithCancel(ctx)
	return &fastCloseWSConn{
		Conn:   websocket.NetConn(connCtx, ws, websocket.MessageBinary),
		ws:     ws,
		cancel: cancel,
	}
}

func (c *fastCloseWSConn) Close() error {
	c.once.Do(func() {
		c.cancel()
		c.err = c.ws.CloseNow()
		_ = c.Conn.Close()
	})
	return c.err
}

type smuxSession struct {
	s *smux.Session
}

// NewSMUXClient creates the dialing-side (Hub) multiplexer over conn.
func NewSMUXClient(conn net.Conn) (Session, error) {
	s, err := smux.Client(conn, smuxConfig())
	if err != nil {
		return nil, err
	}
	return &smuxSession{s: s}, nil
}

// NewSMUXServer creates the serving-side (Host) multiplexer over conn.
func NewSMUXServer(conn net.Conn) (Session, error) {
	s, err := smux.Server(conn, smuxConfig())
	if err != nil {
		return nil, err
	}
	return &smuxSession{s: s}, nil
}

func (m *smuxSession) Accept() (net.Conn, error)  { return m.s.AcceptStream() }
func (m *smuxSession) Close() error               { return m.s.Close() }
func (m *smuxSession) Addr() net.Addr             { return m.s.LocalAddr() }
func (m *smuxSession) CloseChan() <-chan struct{} { return m.s.CloseChan() }
func (m *smuxSession) Transport() string          { return "smux" }

func (m *smuxSession) OpenStream(ctx context.Context) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stream, err := m.s.OpenStream()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = stream.Close()
		return nil, err
	}
	return stream, nil
}

// --- QUIC (github.com/quic-go/quic-go) ---

func quicConfig() *quic.Config {
	return &quic.Config{
		KeepAlivePeriod:            15 * time.Second,
		MaxIdleTimeout:             45 * time.Second,
		MaxIncomingStreams:         512,
		InitialStreamReceiveWindow: 1 << 20,
		MaxStreamReceiveWindow:     4 << 20,
		MaxConnectionReceiveWindow: 16 << 20,
	}
}

// ListenQUICProtos starts a QUIC listener advertising one or more ALPN protocols.
func ListenQUICProtos(addr string, tlsCfg *tls.Config, protos []string) (*quic.Listener, error) {
	cfg := tlsCfg.Clone()
	cfg.NextProtos = append([]string(nil), protos...)
	return quic.ListenAddr(addr, cfg, quicConfig())
}

// DialQUICProto dials a QUIC listener using the specified ALPN protocol.
func DialQUICProto(ctx context.Context, addr string, tlsCfg *tls.Config, proto string) (*quic.Conn, error) {
	cfg := tlsCfg.Clone()
	cfg.NextProtos = []string{proto}
	return quic.DialAddr(ctx, addr, cfg, quicConfig())
}

type quicSession struct {
	conn *quic.Conn
}

// NewQUICSession adapts a quic-go connection into a Session.
func NewQUICSession(conn *quic.Conn) Session {
	return &quicSession{conn: conn}
}

func (q *quicSession) Accept() (net.Conn, error) {
	st, err := q.conn.AcceptStream(q.conn.Context())
	if err != nil {
		return nil, err
	}
	return &quicStreamConn{Stream: st, local: q.conn.LocalAddr(), remote: q.conn.RemoteAddr()}, nil
}

func (q *quicSession) OpenStream(ctx context.Context) (net.Conn, error) {
	st, err := q.conn.OpenStreamSync(ctx)
	if err != nil {
		return nil, err
	}
	return &quicStreamConn{Stream: st, local: q.conn.LocalAddr(), remote: q.conn.RemoteAddr()}, nil
}

func (q *quicSession) Close() error {
	return q.conn.CloseWithError(0, "closed")
}

func (q *quicSession) Addr() net.Addr             { return q.conn.LocalAddr() }
func (q *quicSession) CloseChan() <-chan struct{} { return q.conn.Context().Done() }
func (q *quicSession) Transport() string          { return "quic" }

type quicStreamConn struct {
	*quic.Stream
	local  net.Addr
	remote net.Addr
}

func (c *quicStreamConn) LocalAddr() net.Addr  { return c.local }
func (c *quicStreamConn) RemoteAddr() net.Addr { return c.remote }

// Close satisfies net.Conn.Close by closing both directions of the QUIC stream
// and immediately unblocking any concurrent Read or Write. Outbound bytes
// already accepted by Write are still flushed with FIN via Stream.Close;
// callers needing a send-only half-close should call CloseWrite.
func (c *quicStreamConn) Close() error {
	_ = c.Stream.SetWriteDeadline(time.Now())
	c.Stream.CancelRead(0)
	return c.Stream.Close()
}

// CloseWrite closes only the send direction of the QUIC stream (sending FIN)
// while keeping the receive direction open to drain the peer's response.
func (c *quicStreamConn) CloseWrite() error {
	return c.Stream.Close()
}

// --- Control Stream (Length-Prefixed JSON over Stream #1) ---

// ControlConn frames JSON control messages over a dedicated stream inside the
// unified tunnel, replacing the separate /ws/sync connection.
type ControlConn struct {
	conn    net.Conn
	writing chan struct{}
}

func NewControlConn(conn net.Conn) *ControlConn {
	return &ControlConn{conn: conn, writing: make(chan struct{}, 1)}
}

func (c *ControlConn) WriteFrame(v any) error {
	return c.WriteFrameWithTimeout(v, 20*time.Second)
}

func (c *ControlConn) WriteFrameWithTimeout(v any, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	deadline := time.Now().Add(timeout)
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(raw) > maxControlFrame {
		return fmt.Errorf("control frame exceeds %d bytes", maxControlFrame)
	}
	frame := make([]byte, 4+len(raw))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(raw)))
	copy(frame[4:], raw)
	// Queueing and writing share one budget. A queued writer must never
	// change the deadline of the frame already being written.
	select {
	case c.writing <- struct{}{}:
	case <-time.After(time.Until(deadline)):
		return os.ErrDeadlineExceeded
	}
	defer func() { <-c.writing }()
	if !time.Now().Before(deadline) {
		return os.ErrDeadlineExceeded
	}
	if err := c.conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	defer func() { _ = c.conn.SetWriteDeadline(time.Time{}) }()
	n, err := c.conn.Write(frame)
	if n != len(frame) && err == nil {
		err = io.ErrShortWrite
	}
	if n > 0 && n < len(frame) {
		// A partial length-prefixed frame cannot be followed by another frame.
		_ = c.conn.Close()
	}
	return err
}

func (c *ControlConn) ReadFrame(dst any) error {
	return c.ReadFrameLimit(dst, maxControlFrame)
}

// ReadFrameLimit reads a 4-byte length-prefixed JSON control frame up to
// maxBytes without eagerly allocating a buffer sized to an untrusted length
// prefix before bytes arrive.
func (c *ControlConn) ReadFrameLimit(dst any, maxBytes int) error {
	if maxBytes <= 0 || maxBytes > maxControlFrame {
		maxBytes = maxControlFrame
	}
	var hdr [4]byte
	if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || uint64(n) > uint64(maxBytes) {
		return errors.New("invalid control frame size")
	}
	buf, err := io.ReadAll(io.LimitReader(c.conn, int64(n)))
	if err != nil {
		return err
	}
	if uint64(len(buf)) != uint64(n) {
		return io.ErrUnexpectedEOF
	}
	return json.Unmarshal(buf, dst)
}

func (c *ControlConn) SetReadDeadline(t time.Time) error {
	return c.conn.SetReadDeadline(t)
}

func (c *ControlConn) Close() error {
	return c.conn.Close()
}
