package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"lever/internal/tunnelmux"
)

// blackholeStream simulates a QUIC stream on a NAT-expired/blackholed session:
// writes succeed locally in memory, while reads hang until the read deadline
// expires or the stream/session is closed.
type blackholeStream struct {
	mu       sync.Mutex
	deadline time.Time
	closed   bool
	notify   chan struct{}
}

func newBlackholeStream() *blackholeStream {
	return &blackholeStream{notify: make(chan struct{})}
}

func (s *blackholeStream) wakeLocked() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *blackholeStream) Read(_ []byte) (int, error) {
	for {
		s.mu.Lock()
		closed := s.closed
		dl := s.deadline
		s.mu.Unlock()
		if closed {
			return 0, net.ErrClosed
		}
		if !dl.IsZero() {
			wait := time.Until(dl)
			if wait <= 0 {
				return 0, &timeoutErr{}
			}
			timer := time.NewTimer(wait)
			select {
			case <-timer.C:
				return 0, &timeoutErr{}
			case <-s.notify:
				timer.Stop()
			}
		} else {
			<-s.notify
		}
	}
}

func (s *blackholeStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, net.ErrClosed
	}
	return len(p), nil
}

func (s *blackholeStream) Close() error {
	s.mu.Lock()
	s.closed = true
	s.wakeLocked()
	s.mu.Unlock()
	return nil
}

func (s *blackholeStream) LocalAddr() net.Addr  { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (s *blackholeStream) RemoteAddr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

func (s *blackholeStream) SetDeadline(t time.Time) error {
	s.mu.Lock()
	s.deadline = t
	s.wakeLocked()
	s.mu.Unlock()
	return nil
}

func (s *blackholeStream) SetReadDeadline(t time.Time) error  { return s.SetDeadline(t) }
func (s *blackholeStream) SetWriteDeadline(_ time.Time) error { return nil }

type timeoutErr struct{}

func (*timeoutErr) Error() string   { return "i/o timeout" }
func (*timeoutErr) Timeout() bool   { return true }
func (*timeoutErr) Temporary() bool { return true }

type fakePooledQUICSession struct {
	openFn  func(context.Context) (net.Conn, error)
	closed  atomic.Bool
	closes  atomic.Int32
	closeCh chan struct{}
	once    sync.Once
}

func newFakePooledQUICSession(openFn func(context.Context) (net.Conn, error)) *fakePooledQUICSession {
	return &fakePooledQUICSession{
		openFn:  openFn,
		closeCh: make(chan struct{}),
	}
}

func (f *fakePooledQUICSession) OpenStream(ctx context.Context) (net.Conn, error) {
	if f.openFn != nil {
		return f.openFn(ctx)
	}
	return newBlackholeStream(), nil
}

func (f *fakePooledQUICSession) Accept() (net.Conn, error) { return nil, net.ErrClosed }
func (f *fakePooledQUICSession) Close() error {
	f.closes.Add(1)
	f.once.Do(func() {
		f.closed.Store(true)
		close(f.closeCh)
	})
	return nil
}
func (f *fakePooledQUICSession) Addr() net.Addr             { return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (f *fakePooledQUICSession) CloseChan() <-chan struct{} { return f.closeCh }
func (f *fakePooledQUICSession) Transport() string          { return "quic" }

// TestDialConnectEvictsBlackholedPooledQUICAndFallsBackToWSS verifies that a
// NAT-expired/blackholed session sitting in clientQUICPool is evicted after
// quicPooledStreamTimeout and seamlessly falls back to Happy Eyeballs WSS
// inside the same DialConnect call instead of locking out for 45-60s.
func TestDialConnectEvictsBlackholedPooledQUICAndFallsBackToWSS(t *testing.T) {
	ResetTransportHints()
	defer ResetTransportHints()

	oldTimeout := quicPooledStreamTimeout
	quicPooledStreamTimeout = 120 * time.Millisecond
	t.Cleanup(func() { quicPooledStreamTimeout = oldTimeout })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	rl, err := New(Config{
		Mode:        ModeCloud,
		RelayID:     "test-quic-fallback",
		SigningKeys: map[string]ed25519.PublicKey{"k1": pub},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rl.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer rl.Shutdown(context.Background())

	srv := httptest.NewTLSServer(rl.Handler())
	defer srv.Close()

	// Trust the httptest TLS certificate inside sharedWSTransport so DialOptions
	// can keep TLSConfig == nil (enabling clientQUICPool) while falling back to WSS.
	sharedWSTransportMu.Lock()
	prevWS := sharedWSTransport
	sharedWSTransport = &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true,
		},
	}
	sharedWSTransportMu.Unlock()
	t.Cleanup(func() {
		sharedWSTransportMu.Lock()
		sharedWSTransport = prevWS
		sharedWSTransportMu.Unlock()
	})

	// Bind a UDP socket that never replies to simulate UDP blackholing for fresh QUIC dials.
	udpBlackhole, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udpBlackhole.Close()
	quicPort := udpBlackhole.LocalAddr().(*net.UDPAddr).Port

	accountID := "acc-" + uuid.NewString()
	hostID := uuid.NewString()
	clientID := uuid.NewString()
	mint := func(action, sub, target string) string {
		tok, err := MintTicket(priv, "k1", TicketClaims{
			Issuer:       "https://cloud.test",
			Subject:      sub,
			AccountID:    accountID,
			Action:       action,
			TargetHostID: target,
			Protocol:     ProtocolMTLS,
			RelayID:      "test-quic-fallback",
			JWTID:        uuid.NewString(),
			Reusable:     true,
			IssuedAt:     time.Now().UTC().Unix(),
			ExpiresAt:    time.Now().UTC().Add(5 * time.Minute).Unix(),
		})
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}

	// Register Host over WSS (echoing incoming stream bytes).
	hc, err := DialHost(ctx, DialOptions{
		Endpoint:  srv.URL,
		Ticket:    mint(ActionHost, hostID, ""),
		TLSConfig: &tls.Config{InsecureSkipVerify: true},
	})
	if err != nil {
		t.Fatalf("DialHost: %v", err)
	}
	defer hc.Close()
	go hc.RunControlLoop(ctx, nil)
	go func() {
		for {
			inc, err := hc.AcceptStream()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(inc.Conn)
		}
	}()

	opts := DialOptions{
		Endpoint:     srv.URL,
		QUICPort:     quicPort,
		Ticket:       mint(ActionConnect, clientID, hostID),
		DeviceID:     clientID,
		TargetHostID: hostID,
		Protocol:     ProtocolMTLS,
	}
	poolKey := makeQUICPoolKey(opts)
	poisoned := newFakePooledQUICSession(nil)
	clientQUICPool.put(poolKey, poisoned)

	dialCtx, dialCancel := context.WithTimeout(ctx, 5*time.Second)
	defer dialCancel()
	start := time.Now()
	conn, err := DialConnect(dialCtx, opts)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("DialConnect failed instead of evicting poisoned QUIC and falling back to WSS: %v", err)
	}
	defer conn.Close()

	if !poisoned.closed.Load() {
		t.Fatal("expected poisoned pooled QUIC session to be evicted and closed")
	}
	if clientQUICPool.get(poolKey) != nil {
		t.Fatal("expected poisoned pooled QUIC session to be removed from clientQUICPool")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected fast pooled QUIC eviction + WSS fallback (<2s), took %v", elapsed)
	}

	want := []byte("hello-over-wss-fallback")
	if _, err := conn.Write(want); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("echo mismatch: got %q want %q", got, want)
	}
}

// TestDialConnectPreservesPooledQUICOnCancelTinyDeadlineAndAuthError verifies
// that caller cancellations, impatient sub-budget deadlines, and terminal relay
// auth rejections do not spuriously evict a healthy pooled QUIC session.
func TestDialConnectPreservesPooledQUICOnCancelTinyDeadlineAndAuthError(t *testing.T) {
	ResetTransportHints()
	defer ResetTransportHints()

	oldTimeout := quicPooledStreamTimeout
	quicPooledStreamTimeout = 300 * time.Millisecond
	t.Cleanup(func() { quicPooledStreamTimeout = oldTimeout })

	opts := DialOptions{
		Endpoint:     "https://127.0.0.1:4443",
		QUICPort:     4443,
		Ticket:       "tok",
		DeviceID:     "dev-1",
		TargetHostID: "host-1",
		Protocol:     ProtocolMTLS,
	}
	poolKey := makeQUICPoolKey(opts)

	t.Run("caller_cancel_preserves_pool", func(t *testing.T) {
		sess := newFakePooledQUICSession(nil)
		clientQUICPool.put(poolKey, sess)
		defer clientQUICPool.evict(poolKey, sess)

		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(40*time.Millisecond, cancel)
		if _, err := DialConnect(ctx, opts); err == nil {
			t.Fatal("expected error on canceled context")
		}
		if sess.closed.Load() || clientQUICPool.get(poolKey) != sess {
			t.Fatal("caller cancellation must not evict pooled QUIC session")
		}
	})

	t.Run("tiny_caller_deadline_preserves_pool", func(t *testing.T) {
		sess := newFakePooledQUICSession(nil)
		clientQUICPool.put(poolKey, sess)
		defer clientQUICPool.evict(poolKey, sess)

		// 80ms is strictly smaller than 2*minFallback (600ms), so DialConnect must
		// not treat an impatient caller timeout as proof of a dead QUIC session.
		ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
		defer cancel()
		if _, err := DialConnect(ctx, opts); err == nil {
			t.Fatal("expected timeout error")
		}
		if sess.closed.Load() || clientQUICPool.get(poolKey) != sess {
			t.Fatal("impatient tiny caller deadline must not evict pooled QUIC session")
		}
	})

	t.Run("terminal_auth_error_preserves_pool", func(t *testing.T) {
		sess := newFakePooledQUICSession(func(_ context.Context) (net.Conn, error) {
			a, b := net.Pipe()
			go func() {
				defer b.Close()
				ctrl := tunnelmux.NewControlConn(b)
				var hs QUICHandshake
				if err := ctrl.ReadFrame(&hs); err != nil {
					return
				}
				_ = ctrl.WriteFrame(QUICReply{OK: false, Status: http.StatusUnauthorized, Error: "expired ticket"})
			}()
			return a, nil
		})
		clientQUICPool.put(poolKey, sess)
		defer clientQUICPool.evict(poolKey, sess)

		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		_, err := DialConnect(ctx, opts)
		var authErr AuthError
		if !errors.As(err, &authErr) {
			t.Fatalf("expected AuthError, got %v", err)
		}
		if sess.closed.Load() || clientQUICPool.get(poolKey) != sess {
			t.Fatal("terminal AuthError must not evict pooled QUIC session")
		}
	})
}

func TestQUICConnectPoolPutClosesOverwrittenIdleAndDrainedActiveSessions(t *testing.T) {
	pool := &quicConnectPool{sessions: map[quicPoolKey]*pooledQUICSession{}}
	key := quicPoolKey{endpoint: "https://relay.example.invalid", port: 443}

	// 1. Overwriting an idle session closes it immediately instead of leaking it.
	idleOld := newFakePooledQUICSession(nil)
	fresh := newFakePooledQUICSession(nil)
	pool.put(key, idleOld)
	pool.put(key, fresh)
	if !idleOld.closed.Load() {
		t.Fatal("expected overwritten idle QUIC session to be closed immediately")
	}
	if fresh.closed.Load() || pool.get(key) != fresh {
		t.Fatal("expected replacement QUIC session to remain open and pooled")
	}

	// 2. Overwriting an active session keeps it open while its stream is active,
	// then closes it automatically once the last active stream releases.
	activeEntry := pool.acquire(key)
	if activeEntry == nil || activeEntry.session != fresh {
		t.Fatal("expected acquire to return current pooled session")
	}
	newest := newFakePooledQUICSession(nil)
	pool.put(key, newest)
	if fresh.closed.Load() {
		t.Fatal("active QUIC session must not be force-closed while stream is in flight")
	}
	activeEntry.release()
	if !fresh.closed.Load() || len(pool.draining) != 0 {
		t.Fatal("expected retired QUIC session to close once last active stream released")
	}
	pool.reset(true)
}

func TestQUICConnectPoolFailedDialPreservesActiveStreams(t *testing.T) {
	pool := &quicConnectPool{sessions: map[quicPoolKey]*pooledQUICSession{}}
	key := quicPoolKey{endpoint: "https://relay.example.invalid", port: 443}
	session := newFakePooledQUICSession(nil)
	pool.put(key, session)
	active := pool.acquire(key)
	failed := pool.acquire(key)
	// DialConnect timed out opening a stream to a second host on the
	// same Relay while the first host was still transferring data.
	failed.release()
	pool.evictEntry(key, failed)
	if pool.get(key) != nil {
		t.Fatal("further dials must avoid the suspect session")
	}
	if session.closed.Load() {
		t.Fatal("a single failed dial interrupted the other host's active stream")
	}
	fresh := newFakePooledQUICSession(nil)
	pool.put(key, fresh)
	pool.evictEntry(key, failed) // a second late failure from the original session
	active.release()
	if !session.closed.Load() {
		t.Fatal("retired session leaked after the last stream closed")
	}
	next := pool.acquire(key)
	if next == nil || next.session != fresh || fresh.closed.Load() {
		t.Fatal("a late failure evicted the replacement session")
	}
	pool.reset(true)
	if !fresh.closed.Load() {
		t.Fatal("full network reset must immediately close active sessions")
	}
	next.release()
}

func TestQUICConnectPoolFullResetClosesDrainingSessions(t *testing.T) {
	for _, reason := range []string{"idle-reset", "failed-dial", "replacement"} {
		t.Run(reason, func(t *testing.T) {
			pool := &quicConnectPool{sessions: map[quicPoolKey]*pooledQUICSession{}}
			key := quicPoolKey{endpoint: "https://relay.example.invalid", port: 443}
			old := newFakePooledQUICSession(nil)
			pool.put(key, old)
			stream := pool.acquire(key)
			switch reason {
			case "idle-reset":
				pool.reset(false)
			case "failed-dial":
				pool.evictEntry(key, stream)
			case "replacement":
				pool.put(key, newFakePooledQUICSession(nil))
			}
			if old.closed.Load() || pool.get(key) == old {
				t.Fatal("active session must drain without accepting new streams")
			}
			// The network changed before the existing stream had finished.
			pool.reset(true)
			if !old.closed.Load() {
				t.Fatal("full reset left the draining session alive")
			}
			stream.release()
			if old.closes.Load() != 1 || len(pool.draining) != 0 {
				t.Fatal("late release leaked or closed the drained session twice")
			}
		})
	}
}

func TestQUICConnectPoolLastReleaseRacesNetworkReset(t *testing.T) {
	pool := &quicConnectPool{sessions: map[quicPoolKey]*pooledQUICSession{}}
	key := quicPoolKey{endpoint: "https://relay.example.invalid", port: 443}
	for range 32 {
		session := newFakePooledQUICSession(nil)
		pool.put(key, session)
		first, last := pool.acquire(key), pool.acquire(key)
		pool.reset(false)
		first.release()
		if session.closed.Load() {
			t.Fatal("first release interrupted the last stream")
		}
		var wg sync.WaitGroup
		wg.Go(last.release)
		wg.Go(func() { pool.reset(true) })
		wg.Wait()
		if session.closes.Load() != 1 || len(pool.draining) != 0 {
			t.Fatal("last release and reset must close the session exactly once")
		}
	}
}

func TestDialConnectCancelReleasesSuccessfulQUIC(t *testing.T) {
	for _, canceled := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			pool := &quicConnectPool{sessions: map[quicPoolKey]*pooledQUICSession{}}
			session := newFakePooledQUICSession(nil)
			ps := pool.putEntry(quicPoolKey{}, &pooledQUICSession{session: session, active: 1})
			stream := &pooledQUICConn{Conn: newBlackholeStream(), ps: ps}

			// QUIC claimed the race and canceled WS. Both results are ready
			// before the caller checks whether its own dial was canceled.
			results := make(chan relayDialResult[net.Conn], 2)
			results <- relayDialResult[net.Conn]{err: context.Canceled, transport: "ws"}
			results <- relayDialResult[net.Conn]{conn: stream, transport: "quic"}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if canceled {
				cancel()
			}
			got, err := awaitRelayDial(ctx, results)
			pool.reset(false)
			synctest.Wait()
			if canceled {
				if got != nil || !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled dial = (%v, %v)", got, err)
				}
			} else {
				if err != nil || got != stream || session.closed.Load() {
					t.Fatalf("successful dial lost its live stream: (%v, %v)", got, err)
				}
				_ = got.Close()
			}
			if session.closes.Load() != 1 || len(pool.draining) != 0 {
				t.Fatal("successful stream did not release its session exactly once")
			}
		})
	}
}

func TestRelayDialTerminalErrorClosesLateHost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		results := make(chan relayDialResult[*HostConn], 2)
		rejected := AuthError{Status: http.StatusForbidden}
		results <- relayDialResult[*HostConn]{err: rejected, transport: "ws"}
		if got, err := awaitRelayDial(t.Context(), results); got != nil || err != rejected {
			t.Fatalf("rejected dial = (%v, %v)", got, err)
		}
		// The other transport can still finish after the caller has returned.
		session := newFakePooledQUICSession(nil)
		results <- relayDialResult[*HostConn]{conn: &HostConn{Session: session}, transport: "quic"}
		synctest.Wait()
		if session.closes.Load() != 1 {
			t.Fatal("late host connection was not closed exactly once")
		}
	})
}

func TestRelayDisconnectNotifiesPresenceChanged(t *testing.T) {
	r := &Relay{
		hosts:            map[hostKey]*hostTunnel{},
		presenceNotifyCh: make(chan struct{}, 1),
	}
	_, cancel := context.WithCancel(t.Context())
	defer cancel()
	hk := hostKey{accountID: "acc-1", hostID: "host-1"}
	r.hosts[hk] = &hostTunnel{
		key:     hk,
		cancel:  cancel,
		session: newFakePooledQUICSession(nil),
		bridges: map[*activeBridge]struct{}{},
	}

	hostsClosed, _ := r.Disconnect("acc-1", "host-1", "revoked")
	if hostsClosed != 1 {
		t.Fatalf("expected 1 host closed, got %d", hostsClosed)
	}
	select {
	case <-r.presenceNotifyCh:
	default:
		t.Fatal("expected Relay.Disconnect to signal presenceNotifyCh when disconnecting an active host")
	}
}
