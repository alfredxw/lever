package relay

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/quic-go/quic-go"

	"lever/internal/tunnelmux"
)

const (
	quicHostDialTimeout     = 3 * time.Second
	quicConnectDialTimeout  = 600 * time.Millisecond
	quicConnectMinWSReserve = 1200 * time.Millisecond
	quicNegativeCacheTTL    = 5 * time.Minute
	hostControlReadTimeout  = 60 * time.Second
)

type quicCooldownCache struct {
	gen     atomic.Uint64
	mu      sync.Mutex
	blocked map[string]time.Time
}

var quicCooldown = &quicCooldownCache{
	blocked: map[string]time.Time{},
}

func quicCacheKey(endpoint string, port int) string {
	return strings.TrimRight(strings.TrimSpace(endpoint), "/") + "|" + strconv.Itoa(port)
}

func (c *quicCooldownCache) generation() uint64 {
	return c.gen.Load()
}

func (c *quicCooldownCache) isBlocked(endpoint string, port int) bool {
	key := quicCacheKey(endpoint, port)
	now := time.Now()
	c.mu.Lock()
	until, ok := c.blocked[key]
	if ok && !now.Before(until) {
		delete(c.blocked, key)
		ok = false
	}
	c.mu.Unlock()
	return ok
}

func (c *quicCooldownCache) markBlocked(endpoint string, port int, gen uint64) {
	if c.gen.Load() != gen {
		return
	}
	key := quicCacheKey(endpoint, port)
	c.mu.Lock()
	if c.gen.Load() == gen {
		c.blocked[key] = time.Now().Add(quicNegativeCacheTTL)
	}
	c.mu.Unlock()
}

// ResetTransportHints clears cached QUIC reachability failures so the next dial
// after a network transition (e.g. corporate Wi-Fi -> cellular/home Wi-Fi) retries QUIC.
func ResetTransportHints() {
	quicCooldown.gen.Add(1)
	quicCooldown.mu.Lock()
	clear(quicCooldown.blocked)
	quicCooldown.mu.Unlock()
}

// DialOptions configures a Host or Client connection to a Lever Relay.
type DialOptions struct {
	// Endpoint is the Relay's HTTP(S) base URL (e.g. https://relay-tokyo.lever.wang).
	Endpoint string
	// QUICPort optionally enables QUIC-first transport over UDP before falling
	// back to WebSocket over HTTPS. Set to 0 to use WebSocket directly.
	QUICPort int
	// Ticket is an EdDSA JWT (cloud mode) or shared relay secret (standalone mode).
	Ticket string
	// DeviceID is sent as X-Lever-Device-ID (required in standalone mode).
	DeviceID string
	// TargetHostID is the connect target host (required for DialConnect in standalone mode).
	TargetHostID string
	// Protocol is "mtls-v1" (default) or "web-e2ee-v1".
	Protocol string
	// TLSConfig customizes TLS (e.g. SPKI pin verification via remoteproto.PinnedTLSConfig).
	TLSConfig *tls.Config
	// HTTPClient optionally overrides the HTTP client used for WebSocket dialing.
	HTTPClient *http.Client
}

// HostConn is an established Host reverse tunnel to a Lever Relay.
// Call AcceptStream to receive incoming blind client streams together with
// their routing StreamPreamble.
type HostConn struct {
	Session   tunnelmux.Session
	Ctrl      *tunnelmux.ControlConn
	Hello     ControlFrame
	Transport string // "quic" | "ws"
}

// IncomingStream pairs a raw blind stream from a remote Client with its routing preamble.
type IncomingStream struct {
	Conn     net.Conn
	Preamble StreamPreamble
}

// AcceptRawStream accepts the next raw blind client stream without reading its
// preamble. Long-lived host servers should read the preamble asynchronously via
// ReadIncomingStream so one slow or aborted client cannot stall or kill the tunnel.
func (h *HostConn) AcceptRawStream() (net.Conn, error) {
	return h.Session.Accept()
}

// ReadIncomingStream reads the routing StreamPreamble from an accepted stream
// with a bounded deadline, closing conn if the preamble is invalid or times out.
func ReadIncomingStream(conn net.Conn) (IncomingStream, error) {
	setConnDeadline(conn, 10*time.Second)
	pre, err := ReadPreamble(conn)
	setConnDeadline(conn, 0)
	if err != nil {
		_ = conn.Close()
		return IncomingStream{}, err
	}
	return IncomingStream{Conn: conn, Preamble: pre}, nil
}

// AcceptStream waits for the next client stream opened by the Relay and reads
// its routing preamble. The caller immediately performs end-to-end TLS / E2EE
// handshaking on Conn.
func (h *HostConn) AcceptStream() (IncomingStream, error) {
	conn, err := h.AcceptRawStream()
	if err != nil {
		return IncomingStream{}, err
	}
	return ReadIncomingStream(conn)
}

// RunControlLoop responds to Relay keepalive pings and invokes onFrame for
// control events such as "dropbox_notify" or "revoke".
func (h *HostConn) RunControlLoop(ctx context.Context, onFrame func(ControlFrame)) error {
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = h.Close()
		case <-done:
		}
	}()
	for {
		_ = h.Ctrl.SetReadDeadline(time.Now().Add(hostControlReadTimeout))
		var f ControlFrame
		if err := h.Ctrl.ReadFrame(&f); err != nil {
			return err
		}
		if f.Type == "ping" {
			_ = h.Ctrl.WriteFrame(ControlFrame{Type: "pong", Timestamp: time.Now().Unix()})
			continue
		}
		if onFrame != nil {
			onFrame(f)
		}
	}
}

// Close closes the Host tunnel and underlying transport.
func (h *HostConn) Close() error {
	if h.Ctrl != nil {
		_ = h.Ctrl.Close()
	}
	if h.Session != nil {
		return h.Session.Close()
	}
	return nil
}

// AuthError reports a permanent relay authentication/authorization rejection
// (401/403) so callers do not blindly fall back from QUIC to WebSocket.
type AuthError struct {
	Status  int
	Message string
}

func (e AuthError) Error() string { return fmt.Sprintf("relay auth error (%d): %s", e.Status, e.Message) }

// ConnectError reports an explicit non-auth rejection from the Relay itself
// (such as 503 target host is offline, 402 quota exceeded, or 429 rate limited),
// distinct from a UDP/QUIC transport failure so callers do not fall back to WS.
type ConnectError struct {
	Status  int
	Message string
}

func (e ConnectError) Error() string {
	return fmt.Sprintf("relay connect failed (%d): %s", e.Status, e.Message)
}

func isTerminalRelayError(err error) bool {
	var authErr AuthError
	var connErr ConnectError
	return errors.As(err, &authErr) || errors.As(err, &connErr)
}

// DialHost establishes a Host reverse tunnel to a Lever Relay (QUIC-first when
// QUICPort > 0 and Endpoint is https://, otherwise WebSocket).
func DialHost(ctx context.Context, opts DialOptions) (*HostConn, error) {
	if opts.QUICPort > 0 && strings.HasPrefix(opts.Endpoint, "https://") && !quicCooldown.isBlocked(opts.Endpoint, opts.QUICPort) {
		gen := quicCooldown.generation()
		hc, err := dialHostQUIC(ctx, opts)
		if err == nil {
			return hc, nil
		}
		if isTerminalRelayError(err) || ctx.Err() != nil {
			return nil, err
		}
		quicCooldown.markBlocked(opts.Endpoint, opts.QUICPort, gen)
	}
	return dialHostWS(ctx, opts)
}

func deadlineFromCtx(ctx context.Context, fallback time.Duration) time.Time {
	d := time.Now().Add(fallback)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(d) {
		return ctxDeadline
	}
	return d
}

func dialHostQUIC(ctx context.Context, opts DialOptions) (*HostConn, error) {
	conn, err := dialRelayQUIC(ctx, opts, quicHostDialTimeout)
	if err != nil {
		return nil, err
	}
	session := tunnelmux.NewQUICSession(conn)
	openCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	st, err := session.OpenStream(openCtx)
	cancel()
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	ctrl := tunnelmux.NewControlConn(st)
	if err := ctrl.WriteFrame(QUICHandshake{
		Action:   ActionHost,
		Ticket:   opts.Ticket,
		DeviceID: opts.DeviceID,
	}); err != nil {
		_ = session.Close()
		return nil, err
	}
	_ = ctrl.SetReadDeadline(deadlineFromCtx(ctx, 5*time.Second))
	var reply QUICReply
	err = ctrl.ReadFrame(&reply)
	_ = ctrl.SetReadDeadline(time.Time{})
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	if !reply.OK {
		_ = session.Close()
		if reply.Status == http.StatusUnauthorized || reply.Status == http.StatusForbidden {
			return nil, AuthError{Status: reply.Status, Message: reply.Error}
		}
		return nil, ConnectError{Status: reply.Status, Message: reply.Error}
	}
	_ = ctrl.SetReadDeadline(deadlineFromCtx(ctx, 5*time.Second))
	var hello ControlFrame
	err = ctrl.ReadFrame(&hello)
	_ = ctrl.SetReadDeadline(time.Time{})
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	return &HostConn{Session: session, Ctrl: ctrl, Hello: hello, Transport: "quic"}, nil
}

func dialHostWS(ctx context.Context, opts DialOptions) (*HostConn, error) {
	wsURL, hdr, httpClient, err := buildWSDialParams(opts, "/relay/v1/host")
	if err != nil {
		return nil, err
	}
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	ws, resp, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: hdr,
		HTTPClient: httpClient,
	})
	cancel()
	if err != nil {
		return nil, wrapWSAuthErr(resp, err)
	}
	// Detach the long-lived NetConn from the dial context; HostConn.Close tears it down.
	netConn := websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
	session, err := tunnelmux.NewSMUXServer(netConn)
	if err != nil {
		_ = ws.CloseNow()
		return nil, err
	}
	ctrlStream, err := acceptWithTimeout(ctx, session, 10*time.Second)
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	ctrl := tunnelmux.NewControlConn(ctrlStream)
	_ = ctrl.SetReadDeadline(time.Now().Add(5 * time.Second))
	var hello ControlFrame
	err = ctrl.ReadFrame(&hello)
	_ = ctrl.SetReadDeadline(time.Time{})
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	return &HostConn{Session: session, Ctrl: ctrl, Hello: hello, Transport: "ws"}, nil
}

func connectQUICBudget(ctx context.Context) (time.Duration, bool) {
	deadline, hasDeadline := ctx.Deadline()
	if !hasDeadline {
		return quicConnectDialTimeout, true
	}
	remaining := time.Until(deadline)
	if remaining <= quicConnectMinWSReserve {
		return 0, false
	}
	budget := min(quicConnectDialTimeout, remaining/3)
	if budget < 200*time.Millisecond {
		return 0, false
	}
	return budget, true
}

// DialConnect opens a raw blind net.Conn bridged through the Relay to the target
// Host. The caller runs end-to-end TLS / E2EE directly over the returned net.Conn.
func DialConnect(ctx context.Context, opts DialOptions) (net.Conn, error) {
	if opts.Protocol == "" {
		opts.Protocol = ProtocolMTLS
	}
	if opts.QUICPort > 0 && strings.HasPrefix(opts.Endpoint, "https://") && !quicCooldown.isBlocked(opts.Endpoint, opts.QUICPort) {
		if quicTimeout, ok := connectQUICBudget(ctx); ok {
			gen := quicCooldown.generation()
			conn, err := dialConnectQUIC(ctx, opts, quicTimeout)
			if err == nil {
				return conn, nil
			}
			if isTerminalRelayError(err) || ctx.Err() != nil {
				return nil, err
			}
			quicCooldown.markBlocked(opts.Endpoint, opts.QUICPort, gen)
		}
	}
	return dialConnectWS(ctx, opts)
}

type quicClientConn struct {
	net.Conn
	session tunnelmux.Session
}

func (c *quicClientConn) Close() error {
	err1 := c.Conn.Close()
	err2 := c.session.Close()
	if err1 != nil {
		return err1
	}
	return err2
}

func dialConnectQUIC(ctx context.Context, opts DialOptions, dialTimeout time.Duration) (net.Conn, error) {
	conn, err := dialRelayQUIC(ctx, opts, dialTimeout)
	if err != nil {
		return nil, err
	}
	session := tunnelmux.NewQUICSession(conn)
	openCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	st, err := session.OpenStream(openCtx)
	cancel()
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	ctrl := tunnelmux.NewControlConn(st)
	if err := ctrl.WriteFrame(QUICHandshake{
		Action:       ActionConnect,
		Ticket:       opts.Ticket,
		DeviceID:     opts.DeviceID,
		TargetHostID: opts.TargetHostID,
		Protocol:     opts.Protocol,
	}); err != nil {
		_ = session.Close()
		return nil, err
	}
	_ = ctrl.SetReadDeadline(deadlineFromCtx(ctx, 5*time.Second))
	var reply QUICReply
	err = ctrl.ReadFrame(&reply)
	_ = ctrl.SetReadDeadline(time.Time{})
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	if !reply.OK {
		_ = session.Close()
		if reply.Status == http.StatusUnauthorized || reply.Status == http.StatusForbidden {
			return nil, AuthError{Status: reply.Status, Message: reply.Error}
		}
		return nil, ConnectError{Status: reply.Status, Message: reply.Error}
	}
	return &quicClientConn{Conn: st, session: session}, nil
}

func dialConnectWS(ctx context.Context, opts DialOptions) (net.Conn, error) {
	wsURL, hdr, httpClient, err := buildWSDialParams(opts, "/relay/v1/connect")
	if err != nil {
		return nil, err
	}
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	ws, resp, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: hdr,
		HTTPClient: httpClient,
	})
	cancel()
	if err != nil {
		return nil, wrapWSAuthErr(resp, err)
	}
	// Do NOT bind NetConn's lifetime to the caller's dial ctx: net/http.Transport
	// and gorilla/websocket cancel their dial context as soon as dialing or the
	// first request finishes, which would immediately kill pooled or realtime streams.
	return websocket.NetConn(context.Background(), ws, websocket.MessageBinary), nil
}

func dialRelayQUIC(ctx context.Context, opts DialOptions, timeout time.Duration) (*quic.Conn, error) {
	u, err := url.Parse(opts.Endpoint)
	if err != nil {
		return nil, err
	}
	host := u.Hostname()
	if host == "" {
		return nil, errors.New("missing relay host")
	}
	tlsCfg := opts.TLSConfig
	if tlsCfg == nil {
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS13}
	} else {
		tlsCfg = tlsCfg.Clone()
		tlsCfg.MinVersion = tls.VersionTLS13
	}
	if tlsCfg.ServerName == "" {
		tlsCfg.ServerName = host
	}
	if timeout <= 0 {
		timeout = quicHostDialTimeout
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", opts.QUICPort))
	return tunnelmux.DialQUICProto(dialCtx, addr, tlsCfg, QUICALPN)
}

func buildWSDialParams(opts DialOptions, path string) (string, http.Header, *http.Client, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(opts.Endpoint), "/") + path)
	if err != nil {
		return "", nil, nil, err
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	case "ws", "wss":
	default:
		return "", nil, nil, fmt.Errorf("unsupported relay scheme %q", u.Scheme)
	}
	hdr := http.Header{}
	if opts.Ticket != "" {
		hdr.Set("Authorization", "Bearer "+opts.Ticket)
	}
	if opts.DeviceID != "" {
		hdr.Set("X-Lever-Device-ID", opts.DeviceID)
	}
	if opts.TargetHostID != "" {
		hdr.Set("X-Lever-Target-Host", opts.TargetHostID)
	}
	if opts.Protocol != "" {
		hdr.Set("X-Lever-Protocol", opts.Protocol)
	}
	client := opts.HTTPClient
	if client == nil && opts.TLSConfig != nil {
		client = &http.Client{
			Transport: &http.Transport{TLSClientConfig: opts.TLSConfig.Clone()},
		}
	}
	return u.String(), hdr, client, nil
}

func wrapWSAuthErr(resp *http.Response, orig error) error {
	if resp == nil {
		return orig
	}
	var msg string
	if resp.Body != nil {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		msg = strings.TrimSpace(string(b))
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return AuthError{Status: resp.StatusCode, Message: msg}
	}
	if resp.StatusCode >= 400 {
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return ConnectError{Status: resp.StatusCode, Message: msg}
	}
	return orig
}

func acceptWithTimeout(ctx context.Context, s tunnelmux.Session, d time.Duration) (net.Conn, error) {
	type res struct {
		c   net.Conn
		err error
	}
	ch := make(chan res, 1)
	go func() {
		c, err := s.Accept()
		ch <- res{c: c, err: err}
	}()
	select {
	case r := <-ch:
		return r.c, r.err
	case <-time.After(d):
		_ = s.Close()
		return nil, errors.New("timed out waiting for relay control stream")
	case <-ctx.Done():
		_ = s.Close()
		return nil, ctx.Err()
	}
}
