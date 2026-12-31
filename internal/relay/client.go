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
	quicHostDialTimeout    = 4 * time.Second
	quicHostWSStagger      = 450 * time.Millisecond
	quicConnectDialTimeout = 4 * time.Second
	quicConnectWSStagger   = 300 * time.Millisecond
	quicNegativeCacheTTL   = 90 * time.Second
	hostControlReadTimeout = 55 * time.Second
)

// quicPooledStreamTimeout bounds how long opening a connect stream on an
// already-pooled QUIC session may wait before assuming the UDP path/NAT
// mapping died, evicting the session, and falling back to Happy Eyeballs.
var quicPooledStreamTimeout = 2500 * time.Millisecond

var (
	relayTLSSessionCache = tls.NewLRUClientSessionCache(64)

	sharedWSTransportMu sync.Mutex
	sharedWSTransport   *http.Transport
)

func getSharedWSTransport() *http.Transport {
	sharedWSTransportMu.Lock()
	defer sharedWSTransportMu.Unlock()
	if sharedWSTransport == nil {
		sharedWSTransport = &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:       10 * time.Second,
				KeepAlive:     30 * time.Second,
				FallbackDelay: 150 * time.Millisecond,
			}).DialContext,
			ForceAttemptHTTP2: false,
			MaxIdleConns:      16,
			IdleConnTimeout:   45 * time.Second,
			TLSClientConfig: &tls.Config{
				MinVersion:         tls.VersionTLS12,
				ClientSessionCache: relayTLSSessionCache,
			},
		}
	}
	return sharedWSTransport
}

type quicPoolKey struct {
	endpoint string
	port     int
	tlsCfg   *tls.Config
}

type pooledQUICSession struct {
	session   tunnelmux.Session
	mu        sync.Mutex
	active    int
	retiredBy *quicConnectPool
}

func (ps *pooledQUICSession) acquire() bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.retiredBy != nil {
		return false
	}
	ps.active++
	return true
}

func (ps *pooledQUICSession) release() {
	ps.mu.Lock()
	ps.active--
	p, last := ps.retiredBy, ps.active == 0
	ps.mu.Unlock()
	if p == nil || !last {
		return
	}

	// Never take the pool lock while holding the session lock. A full
	// network reset may already have claimed this session for closing.
	p.mu.Lock()
	_, draining := p.draining[ps]
	delete(p.draining, ps)
	p.mu.Unlock()
	if draining {
		_ = ps.session.Close()
	}
}

type pooledQUICConn struct {
	net.Conn
	ps   *pooledQUICSession
	once sync.Once
}

func (c *pooledQUICConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.ps.release)
	return err
}

type quicConnectPool struct {
	mu       sync.Mutex
	sessions map[quicPoolKey]*pooledQUICSession
	draining map[*pooledQUICSession]struct{}
}

var clientQUICPool = &quicConnectPool{
	sessions: map[quicPoolKey]*pooledQUICSession{},
}

func makeQUICPoolKey(opts DialOptions) quicPoolKey {
	return quicPoolKey{
		endpoint: strings.TrimRight(strings.TrimSpace(opts.Endpoint), "/"),
		port:     opts.QUICPort,
		tlsCfg:   opts.TLSConfig,
	}
}

func (p *quicConnectPool) get(key quicPoolKey) tunnelmux.Session {
	p.mu.Lock()
	defer p.mu.Unlock()
	ps := p.sessions[key]
	if ps == nil {
		return nil
	}
	select {
	case <-ps.session.CloseChan():
		delete(p.sessions, key)
		return nil
	default:
		return ps.session
	}
}

func (p *quicConnectPool) acquire(key quicPoolKey) *pooledQUICSession {
	p.mu.Lock()
	defer p.mu.Unlock()
	ps := p.sessions[key]
	if ps == nil {
		return nil
	}
	select {
	case <-ps.session.CloseChan():
		delete(p.sessions, key)
		return nil
	default:
		if !ps.acquire() {
			delete(p.sessions, key)
			return nil
		}
		return ps
	}
}

func (p *quicConnectPool) put(key quicPoolKey, s tunnelmux.Session) {
	p.putEntry(key, &pooledQUICSession{session: s})
}

// retireLocked moves an active session out of circulation without losing
// track of it across a network reset. Close idle sessions after unlocking.
func (p *quicConnectPool) retireLocked(ps *pooledQUICSession) (closeNow bool) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.retiredBy = p
	if ps.active == 0 {
		return true
	}
	if p.draining == nil {
		p.draining = make(map[*pooledQUICSession]struct{})
	}
	p.draining[ps] = struct{}{}
	return false
}

func (p *quicConnectPool) putEntry(key quicPoolKey, ps *pooledQUICSession) *pooledQUICSession {
	p.mu.Lock()
	old := p.sessions[key]
	p.sessions[key] = ps
	closeOld := old != nil && old != ps && p.retireLocked(old)
	p.mu.Unlock()
	if closeOld {
		_ = old.session.Close()
	}
	return ps
}

func (p *quicConnectPool) evict(key quicPoolKey, s tunnelmux.Session) {
	p.mu.Lock()
	if cur := p.sessions[key]; cur != nil && cur.session == s {
		delete(p.sessions, key)
	}
	p.mu.Unlock()
	if s != nil {
		_ = s.Close()
	}
}

func (p *quicConnectPool) evictEntry(key quicPoolKey, ps *pooledQUICSession) {
	p.mu.Lock()
	if ps == nil || p.sessions[key] != ps {
		p.mu.Unlock()
		return
	}
	delete(p.sessions, key)
	// A failed new stream does not prove that existing streams to other
	// hosts on this Relay are dead. Drain them just as on pool replacement.
	closeNow := p.retireLocked(ps)
	p.mu.Unlock()
	if closeNow {
		_ = ps.session.Close()
	}
}

func (p *quicConnectPool) reset(closeActive bool) {
	p.mu.Lock()
	list := make([]*pooledQUICSession, 0, len(p.sessions))
	for k, ps := range p.sessions {
		delete(p.sessions, k)
		if closeActive || p.retireLocked(ps) {
			list = append(list, ps)
		}
	}
	if closeActive {
		for ps := range p.draining {
			list = append(list, ps)
		}
		p.draining = nil
	}
	p.mu.Unlock()
	for _, ps := range list {
		_ = ps.session.Close()
	}
}

func endpointUsesHTTPProxy(endpoint string) bool {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || u.Host == "" {
		return false
	}
	p, err := http.ProxyFromEnvironment(&http.Request{URL: u})
	return err == nil && p != nil
}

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

// ResetTransportHints clears cached QUIC reachability failures, closes pooled
// client QUIC sessions, and recycles idle WS transport sockets so the next dial
// after a network transition (e.g. corporate Wi-Fi -> cellular/home Wi-Fi) starts fresh.
func ResetTransportHints() {
	resetTransportHints(true)
}

// ResetIdleTransportHints makes subsequent dials start fresh when reconnecting
// a single peer. Existing streams on other peers may share its QUIC session.
func ResetIdleTransportHints() {
	resetTransportHints(false)
}

func resetTransportHints(closeActive bool) {
	quicCooldown.gen.Add(1)
	quicCooldown.mu.Lock()
	clear(quicCooldown.blocked)
	quicCooldown.mu.Unlock()
	clientQUICPool.reset(closeActive)
	sharedWSTransportMu.Lock()
	tr := sharedWSTransport
	sharedWSTransportMu.Unlock()
	if tr != nil {
		tr.CloseIdleConnections()
	}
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
	var sessionClosed <-chan struct{}
	if h.Session != nil {
		sessionClosed = h.Session.CloseChan()
	}
	go func() {
		select {
		case <-ctx.Done():
			_ = h.Close()
		case <-sessionClosed:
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
			if err := h.Ctrl.WriteFrame(ControlFrame{Type: "pong", Timestamp: time.Now().Unix()}); err != nil {
				return err
			}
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

func (e AuthError) Error() string {
	return fmt.Sprintf("relay auth error (%d): %s", e.Status, e.Message)
}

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

type relayDialResult[T io.Closer] struct {
	conn      T
	err       error
	transport string
}

// Each transport posts exactly once. Only the winner can post a connection,
// but the loser's cancellation can reach us before that successful result.
func awaitRelayDial[T io.Closer](ctx context.Context, results <-chan relayDialResult[T]) (T, error) {
	var zero T
	var firstErr error
	for i := range 2 {
		r := <-results
		if r.err == nil {
			return r.conn, nil
		}
		if isTerminalRelayError(r.err) || ctx.Err() != nil {
			if i == 0 {
				// Don't delay cancellation waiting for the other dial to finish.
				go func() {
					if other := <-results; other.err == nil {
						_ = other.conn.Close()
					}
				}()
			}
			return zero, r.err
		}
		if firstErr == nil || r.transport == "ws" {
			firstErr = r.err
		}
	}
	return zero, firstErr
}

// DialHost establishes a Host reverse tunnel to a Lever Relay using Happy Eyeballs
// QUIC-first racing when QUICPort > 0 and Endpoint is https://, otherwise WebSocket.
func DialHost(ctx context.Context, opts DialOptions) (*HostConn, error) {
	if opts.QUICPort > 0 && strings.HasPrefix(opts.Endpoint, "https://") && !endpointUsesHTTPProxy(opts.Endpoint) && !quicCooldown.isBlocked(opts.Endpoint, opts.QUICPort) {
		return dialHostHappyEyeballs(ctx, opts)
	}
	return dialHostWS(ctx, opts)
}

func dialHostHappyEyeballs(ctx context.Context, opts DialOptions) (*HostConn, error) {
	gen := quicCooldown.generation()
	quicCtx, quicCancel := context.WithCancel(ctx)
	wsCtx, wsCancel := context.WithCancel(ctx)
	defer quicCancel()
	defer wsCancel()

	type dialRes = relayDialResult[*HostConn]
	resCh := make(chan dialRes, 2)
	quicFailed := make(chan struct{})
	var claimed atomic.Bool

	// Start QUIC handshake first (no ticket is sent until UDP+TLS 1.3 completes).
	go func() {
		conn, err := dialRelayQUIC(quicCtx, opts, quicHostDialTimeout)
		if err != nil {
			close(quicFailed)
			resCh <- dialRes{err: err, transport: "quic"}
			return
		}
		if !claimed.CompareAndSwap(false, true) {
			_ = conn.CloseWithError(0, "superseded")
			resCh <- dialRes{err: context.Canceled, transport: "quic"}
			return
		}
		wsCancel()
		hc, err := completeHostQUIC(ctx, conn, opts)
		resCh <- dialRes{conn: hc, err: err, transport: "quic"}
	}()

	// Start WSS after stagger (or immediately if QUIC dial errors early).
	go func() {
		timer := time.NewTimer(quicHostWSStagger)
		defer timer.Stop()
		select {
		case <-wsCtx.Done():
			resCh <- dialRes{err: wsCtx.Err(), transport: "ws"}
			return
		case <-quicFailed:
		case <-timer.C:
		}
		if claimed.Load() {
			resCh <- dialRes{err: context.Canceled, transport: "ws"}
			return
		}
		hc, err := dialHostWS(wsCtx, opts)
		if err != nil {
			resCh <- dialRes{err: err, transport: "ws"}
			return
		}
		if !claimed.CompareAndSwap(false, true) {
			_ = hc.Close()
			resCh <- dialRes{err: context.Canceled, transport: "ws"}
			return
		}
		quicCancel()
		quicCooldown.markBlocked(opts.Endpoint, opts.QUICPort, gen)
		resCh <- dialRes{conn: hc, transport: "ws"}
	}()

	return awaitRelayDial(ctx, resCh)
}

func deadlineFromCtx(ctx context.Context, fallback time.Duration) time.Time {
	d := time.Now().Add(fallback)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(d) {
		return ctxDeadline
	}
	return d
}

func completeHostQUIC(ctx context.Context, conn *quic.Conn, opts DialOptions) (*HostConn, error) {
	session := tunnelmux.NewQUICSession(conn)
	openCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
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
	_ = ctrl.SetReadDeadline(deadlineFromCtx(ctx, 10*time.Second))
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
	_ = ctrl.SetReadDeadline(deadlineFromCtx(ctx, 10*time.Second))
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
	netConn := tunnelmux.WebSocketNetConn(context.Background(), ws)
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
	_ = ctrl.SetReadDeadline(deadlineFromCtx(ctx, 10*time.Second))
	var hello ControlFrame
	err = ctrl.ReadFrame(&hello)
	_ = ctrl.SetReadDeadline(time.Time{})
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	return &HostConn{Session: session, Ctrl: ctrl, Hello: hello, Transport: "ws"}, nil
}

// pooledQUICStreamBudget returns a per-attempt timeout strictly shorter than
// ctx's remaining deadline so a dead pooled QUIC session can be evicted and
// retried via Happy Eyeballs (fresh QUIC + WSS) within the same DialConnect.
func pooledQUICStreamBudget(ctx context.Context) (time.Duration, bool) {
	budget := quicPooledStreamTimeout
	if budget <= 0 {
		return 0, false
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return budget, true
	}
	rem := time.Until(deadline)
	if rem <= 0 {
		return 0, false
	}
	minFallback := min(budget, time.Second)
	if rem < 2*minFallback {
		return 0, false
	}
	if rem-budget < budget {
		return rem / 2, true
	}
	return budget, true
}

// DialConnect opens a raw blind net.Conn bridged through the Relay to the target
// Host. The caller runs end-to-end TLS / E2EE directly over the returned net.Conn.
func DialConnect(ctx context.Context, opts DialOptions) (net.Conn, error) {
	if opts.Protocol == "" {
		opts.Protocol = ProtocolMTLS
	}
	if opts.QUICPort > 0 && strings.HasPrefix(opts.Endpoint, "https://") && !endpointUsesHTTPProxy(opts.Endpoint) && !quicCooldown.isBlocked(opts.Endpoint, opts.QUICPort) {
		canPool := opts.TLSConfig == nil
		poolKey := makeQUICPoolKey(opts)
		if canPool {
			if pooled := clientQUICPool.acquire(poolKey); pooled != nil {
				streamCtx := ctx
				var cancel context.CancelFunc
				bounded := false
				if budget, ok := pooledQUICStreamBudget(ctx); ok {
					streamCtx, cancel = context.WithTimeout(ctx, budget)
					bounded = true
				}
				conn, err := openConnectStreamQUIC(streamCtx, pooled.session, opts, false)
				if cancel != nil {
					cancel()
				}
				if err == nil {
					return &pooledQUICConn{Conn: conn, ps: pooled}, nil
				}
				pooled.release()
				if isTerminalRelayError(err) || errors.Is(ctx.Err(), context.Canceled) {
					return nil, err
				}
				if ctx.Err() == nil || (bounded && errors.Is(streamCtx.Err(), context.DeadlineExceeded)) {
					clientQUICPool.evictEntry(poolKey, pooled)
				}
				if ctx.Err() != nil {
					return nil, err
				}
			}
		}
		return dialConnectHappyEyeballs(ctx, opts, poolKey, canPool)
	}
	return dialConnectWS(ctx, opts)
}

func dialConnectHappyEyeballs(ctx context.Context, opts DialOptions, poolKey quicPoolKey, canPool bool) (net.Conn, error) {
	gen := quicCooldown.generation()
	quicCtx, quicCancel := context.WithCancel(ctx)
	wsCtx, wsCancel := context.WithCancel(ctx)
	defer quicCancel()
	defer wsCancel()

	type dialRes = relayDialResult[net.Conn]
	resCh := make(chan dialRes, 2)
	quicFailed := make(chan struct{})
	var claimed atomic.Bool

	// Start QUIC UDP+TLS 1.3 handshake immediately (no ticket sent until handshake succeeds).
	go func() {
		qconn, err := dialRelayQUIC(quicCtx, opts, quicConnectDialTimeout)
		if err != nil {
			close(quicFailed)
			resCh <- dialRes{err: err, transport: "quic"}
			return
		}
		session := tunnelmux.NewQUICSession(qconn)
		if !claimed.CompareAndSwap(false, true) {
			if canPool {
				// WSS already won; keep the newly established QUIC session pooled for subsequent streams.
				clientQUICPool.put(poolKey, session)
			} else {
				_ = session.Close()
			}
			resCh <- dialRes{err: context.Canceled, transport: "quic"}
			return
		}
		wsCancel()
		st, err := openConnectStreamQUIC(ctx, session, opts, !canPool)
		if err != nil {
			if canPool {
				_ = session.Close()
			}
			resCh <- dialRes{err: err, transport: "quic"}
			return
		}
		if canPool {
			ps := &pooledQUICSession{session: session, active: 1}
			clientQUICPool.putEntry(poolKey, ps)
			st = &pooledQUICConn{Conn: st, ps: ps}
		}
		resCh <- dialRes{conn: st, transport: "quic"}
	}()

	// Stagger WSS dial behind QUIC so high-RTT UDP still wins without blacklisting QUIC,
	// while UDP-blackholed networks fail over to WSS in ~300ms + TCP/TLS/WS RTT.
	go func() {
		timer := time.NewTimer(quicConnectWSStagger)
		defer timer.Stop()
		select {
		case <-wsCtx.Done():
			resCh <- dialRes{err: wsCtx.Err(), transport: "ws"}
			return
		case <-quicFailed:
		case <-timer.C:
		}
		if claimed.Load() {
			resCh <- dialRes{err: context.Canceled, transport: "ws"}
			return
		}
		wsConn, err := dialConnectWS(wsCtx, opts)
		if err != nil {
			resCh <- dialRes{err: err, transport: "ws"}
			return
		}
		if !claimed.CompareAndSwap(false, true) {
			_ = wsConn.Close()
			resCh <- dialRes{err: context.Canceled, transport: "ws"}
			return
		}
		quicCancel()
		quicCooldown.markBlocked(opts.Endpoint, opts.QUICPort, gen)
		resCh <- dialRes{conn: wsConn, err: nil, transport: "ws"}
	}()

	return awaitRelayDial(ctx, resCh)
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

func openConnectStreamQUIC(ctx context.Context, session tunnelmux.Session, opts DialOptions, ownsSession bool) (net.Conn, error) {
	openCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	st, err := session.OpenStream(openCtx)
	cancel()
	if err != nil {
		if ownsSession {
			_ = session.Close()
		}
		return nil, err
	}
	_ = st.SetDeadline(time.Now().Add(10 * time.Second))
	stopDeadline := context.AfterFunc(ctx, func() {
		_ = st.SetDeadline(time.Now())
	})
	ctrl := tunnelmux.NewControlConn(st)
	if err := ctrl.WriteFrame(QUICHandshake{
		Action:       ActionConnect,
		Ticket:       opts.Ticket,
		DeviceID:     opts.DeviceID,
		TargetHostID: opts.TargetHostID,
		Protocol:     opts.Protocol,
	}); err != nil {
		stopDeadline()
		_ = st.Close()
		if ownsSession {
			_ = session.Close()
		}
		return nil, err
	}
	var reply QUICReply
	err = ctrl.ReadFrame(&reply)
	cancelled := !stopDeadline()
	if err == nil && cancelled && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = st.Close()
		if ownsSession {
			_ = session.Close()
		}
		return nil, err
	}
	_ = st.SetDeadline(time.Time{})
	if !reply.OK {
		_ = st.Close()
		if ownsSession {
			_ = session.Close()
		}
		if reply.Status == http.StatusUnauthorized || reply.Status == http.StatusForbidden {
			return nil, AuthError{Status: reply.Status, Message: reply.Error}
		}
		return nil, ConnectError{Status: reply.Status, Message: reply.Error}
	}
	if ownsSession {
		return &quicClientConn{Conn: st, session: session}, nil
	}
	return st, nil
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
	return tunnelmux.WebSocketNetConn(context.Background(), ws), nil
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
		tlsCfg = &tls.Config{
			MinVersion:         tls.VersionTLS13,
			ClientSessionCache: relayTLSSessionCache,
		}
	} else {
		tlsCfg = tlsCfg.Clone()
		tlsCfg.MinVersion = tls.VersionTLS13
		if tlsCfg.ClientSessionCache == nil {
			tlsCfg.ClientSessionCache = relayTLSSessionCache
		}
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
	if client == nil {
		if opts.TLSConfig == nil {
			client = &http.Client{Transport: getSharedWSTransport()}
		} else {
			tlsCfg := opts.TLSConfig.Clone()
			if tlsCfg.ClientSessionCache == nil {
				tlsCfg.ClientSessionCache = relayTLSSessionCache
			}
			tr := &http.Transport{
				Proxy: http.ProxyFromEnvironment,
				DialContext: (&net.Dialer{
					Timeout:       10 * time.Second,
					KeepAlive:     30 * time.Second,
					FallbackDelay: 150 * time.Millisecond,
				}).DialContext,
				ForceAttemptHTTP2: false,
				TLSClientConfig:   tlsCfg,
			}
			client = &http.Client{Transport: tr}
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
