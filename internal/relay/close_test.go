package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"lever/internal/tunnelmux"
)

type deadlineTrackingConn struct {
	net.Conn
	lastWriteDeadline time.Time
}

func (c *deadlineTrackingConn) SetWriteDeadline(t time.Time) error {
	c.lastWriteDeadline = t
	return c.Conn.SetWriteDeadline(t)
}

func TestControlConnWriteFrameClearsWriteDeadline(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	tracked := &deadlineTrackingConn{Conn: a}
	ctrl := tunnelmux.NewControlConn(tracked)
	done := make(chan error, 1)
	go func() {
		var got QUICHandshake
		done <- tunnelmux.NewControlConn(b).ReadFrame(&got)
	}()
	if err := ctrl.WriteFrame(QUICHandshake{Action: ActionConnect, Ticket: "tok"}); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if !tracked.lastWriteDeadline.IsZero() {
		t.Fatalf("WriteFrame left a stale write deadline (%v) on underlying stream", tracked.lastWriteDeadline)
	}
}

func TestQUICMultiplexedConnectStreamsAndHostTakeoverDrain(t *testing.T) {
	ResetTransportHints()
	defer ResetTransportHints()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	getCert, _, err := SelfSignedTLS(filepath.Join(t.TempDir(), "relay-tls.key"))
	if err != nil {
		t.Fatal(err)
	}
	rl, err := New(Config{
		Mode:        ModeCloud,
		RelayID:     "test-mux",
		SigningKeys: map[string]ed25519.PublicKey{"k1": pub},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rl.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer rl.Shutdown(context.Background())

	go func() {
		_ = rl.ServeQUIC(ctx, "127.0.0.1:0", &tls.Config{
			MinVersion:     tls.VersionTLS13,
			GetCertificate: getCert,
		})
	}()
	var quicPort int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		quicPort = int(rl.quicPort.Load())
		if quicPort > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if quicPort == 0 {
		t.Fatal("QUIC listener did not start")
	}

	accountID := "acc-" + uuid.NewString()
	hostID := uuid.NewString()
	clientID := uuid.NewString()
	mint := func(action, sub, target string, reusable bool) string {
		tok, err := MintTicket(priv, "k1", TicketClaims{
			Issuer:       "https://cloud.test",
			Subject:      sub,
			AccountID:    accountID,
			Action:       action,
			TargetHostID: target,
			Protocol:     ProtocolMTLS,
			RelayID:      "test-mux",
			JWTID:        uuid.NewString(),
			Reusable:     reusable,
			IssuedAt:     time.Now().UTC().Unix(),
			ExpiresAt:    time.Now().UTC().Add(5 * time.Minute).Unix(),
		})
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}

	insecureTLS := &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true}
	endpoint := "https://127.0.0.1:1"
	hc1, err := DialHost(ctx, DialOptions{
		Endpoint:  endpoint,
		QUICPort:  quicPort,
		Ticket:    mint(ActionHost, hostID, "", false),
		TLSConfig: insecureTLS,
	})
	if err != nil {
		t.Fatalf("DialHost 1: %v", err)
	}
	defer hc1.Close()
	go hc1.RunControlLoop(ctx, nil)

	// Host 1 echoes after reading, holding stream open briefly to test takeover drain.
	streamRelease := make(chan struct{})
	go func() {
		for {
			inc, err := hc1.AcceptStream()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 64)
				n, err := c.Read(buf)
				if err != nil {
					return
				}
				<-streamRelease
				_, _ = c.Write(buf[:n])
			}(inc.Conn)
		}
	}()

	// Open TWO ActionConnect streams over a SINGLE QUIC connection.
	qconn, err := dialRelayQUIC(ctx, DialOptions{
		Endpoint:  endpoint,
		QUICPort:  quicPort,
		TLSConfig: insecureTLS,
	}, 2*time.Second)
	if err != nil {
		t.Fatalf("dialRelayQUIC: %v", err)
	}
	sess := tunnelmux.NewQUICSession(qconn)
	defer sess.Close()

	reuseTok := mint(ActionConnect, clientID, hostID, true)
	st1, err := openConnectStreamQUIC(ctx, sess, DialOptions{
		Endpoint:     endpoint,
		QUICPort:     quicPort,
		Ticket:       reuseTok,
		TargetHostID: hostID,
		Protocol:     ProtocolMTLS,
	}, false)
	if err != nil {
		t.Fatalf("open stream 1: %v", err)
	}
	defer st1.Close()

	st2, err := openConnectStreamQUIC(ctx, sess, DialOptions{
		Endpoint:     endpoint,
		QUICPort:     quicPort,
		Ticket:       reuseTok,
		TargetHostID: hostID,
		Protocol:     ProtocolMTLS,
	}, false)
	if err != nil {
		t.Fatalf("open stream 2 on same QUIC conn: %v", err)
	}
	defer st2.Close()

	if _, err := st1.Write([]byte("ping-1")); err != nil {
		t.Fatalf("write st1: %v", err)
	}
	if _, err := st2.Write([]byte("ping-2")); err != nil {
		t.Fatalf("write st2: %v", err)
	}

	// Host 2 takes over while st1 and st2 are still in flight on Host 1.
	hc2, err := DialHost(ctx, DialOptions{
		Endpoint:  endpoint,
		QUICPort:  quicPort,
		Ticket:    mint(ActionHost, hostID, "", false),
		TLSConfig: insecureTLS,
	})
	if err != nil {
		t.Fatalf("DialHost 2 takeover: %v", err)
	}
	defer hc2.Close()
	go hc2.RunControlLoop(ctx, nil)

	// Allow in-flight streams on Host 1 to finish during the drain grace period.
	time.Sleep(100 * time.Millisecond)
	close(streamRelease)

	for i, tc := range []struct {
		st   net.Conn
		want string
	}{{st1, "ping-1"}, {st2, "ping-2"}} {
		buf := make([]byte, len(tc.want))
		if _, err := io.ReadFull(tc.st, buf); err != nil {
			t.Fatalf("stream %d did not survive host takeover drain: %v", i+1, err)
		}
		if !bytes.Equal(buf, []byte(tc.want)) {
			t.Fatalf("stream %d got %q, want %q", i+1, buf, tc.want)
		}
	}
	// Verify health JSON still exposes quicPort cleanly.
	var h struct {
		QUICPort int `json:"quicPort"`
	}
	rec := httptest.NewRecorder()
	rl.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/relay/v1/health", nil))
	if err := json.NewDecoder(rec.Body).Decode(&h); err != nil || h.QUICPort != quicPort {
		t.Fatalf("unexpected health response: %v / %+v", err, h)
	}
}

func TestRelayCloseWithUnresponsivePeer(t *testing.T) {
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		<-stop // Do not read or acknowledge the close frame.
	}))
	defer srv.Close()
	defer close(stop)
	conn, err := DialConnect(t.Context(), DialOptions{Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_ = conn.Close()
	elapsed := time.Since(start)
	t.Logf("stalled websocket close: %v", elapsed)
	if elapsed > time.Second {
		t.Fatal("close waited for the dead peer")
	}
}

func TestQUICUnauthenticatedStream1ClosesSessionAndEnforcesLimits(t *testing.T) {
	ResetTransportHints()
	defer ResetTransportHints()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	getCert, _, err := SelfSignedTLS(filepath.Join(t.TempDir(), "relay-tls.key"))
	if err != nil {
		t.Fatal(err)
	}
	rl, err := New(Config{
		Mode:   ModeStandalone,
		Secret: "valid-secret-0123456789",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rl.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer rl.Shutdown(context.Background())

	go func() {
		_ = rl.ServeQUIC(ctx, "127.0.0.1:0", &tls.Config{
			MinVersion:     tls.VersionTLS13,
			GetCertificate: getCert,
		})
	}()
	var quicPort int
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if quicPort = int(rl.quicPort.Load()); quicPort > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if quicPort == 0 {
		t.Fatal("QUIC listener did not start")
	}

	insecureTLS := &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true}
	endpoint := "https://127.0.0.1:1"

	// 1. Invalid credentials on Stream #1 must close the entire QUIC session immediately
	// so opening a second stream on the same session fails.
	qconn, err := dialRelayQUIC(ctx, DialOptions{Endpoint: endpoint, QUICPort: quicPort, TLSConfig: insecureTLS}, 2*time.Second)
	if err != nil {
		t.Fatalf("dialRelayQUIC: %v", err)
	}
	sess := tunnelmux.NewQUICSession(qconn)
	defer sess.Close()
	_, err = openConnectStreamQUIC(ctx, sess, DialOptions{
		Endpoint:     endpoint,
		QUICPort:     quicPort,
		Ticket:       "wrong-secret",
		DeviceID:     "attacker-dev",
		TargetHostID: "target-host",
		Protocol:     ProtocolMTLS,
	}, false)
	var authErr AuthError
	if !errors.As(err, &authErr) || authErr.Status != http.StatusUnauthorized {
		t.Fatalf("expected 401 AuthError, got %T: %v", err, err)
	}
	select {
	case <-sess.CloseChan():
	case <-time.After(2 * time.Second):
		t.Fatal("QUIC session remained open after unauthenticated Stream #1 rejection")
	}

	// 2. Oversized pre-auth QUICHandshake (>16 KiB) must be rejected and close the session.
	qconn2, err := dialRelayQUIC(ctx, DialOptions{Endpoint: endpoint, QUICPort: quicPort, TLSConfig: insecureTLS}, 2*time.Second)
	if err != nil {
		t.Fatalf("dialRelayQUIC 2: %v", err)
	}
	sess2 := tunnelmux.NewQUICSession(qconn2)
	defer sess2.Close()
	st2, err := sess2.OpenStream(ctx)
	if err != nil {
		t.Fatalf("OpenStream 2: %v", err)
	}
	var hugeHdr [4]byte
	binary.BigEndian.PutUint32(hugeHdr[:], 64<<10)
	_, _ = st2.Write(hugeHdr[:])
	_, _ = st2.Write([]byte(strings.Repeat("A", 32)))
	select {
	case <-sess2.CloseChan():
	case <-time.After(2 * time.Second):
		t.Fatal("QUIC session remained open after oversized pre-auth handshake header")
	}

	// 3. Saturated quicAuthSem rejects new unauthenticated connections promptly.
	// Wait for the rejected connections above to finish unwinding their defer releaseAuthSlot()
	// so a late release does not free a slot right after we fill the semaphore.
	for deadline := time.Now().Add(2 * time.Second); len(rl.quicAuthSem) > 0 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	if got := len(rl.quicAuthSem); got != 0 {
		t.Fatalf("expected quicAuthSem to drain before saturation test, got %d", got)
	}
	filled := 0
	for len(rl.quicAuthSem) < cap(rl.quicAuthSem) {
		rl.quicAuthSem <- struct{}{}
		filled++
	}
	defer func() {
		for range filled {
			<-rl.quicAuthSem
		}
	}()
	qconn3, err := dialRelayQUIC(ctx, DialOptions{Endpoint: endpoint, QUICPort: quicPort, TLSConfig: insecureTLS}, 2*time.Second)
	if err == nil {
		sess3 := tunnelmux.NewQUICSession(qconn3)
		defer sess3.Close()
		select {
		case <-sess3.CloseChan():
		case <-time.After(2 * time.Second):
			t.Fatal("QUIC connection was not closed when unauthenticated handshake semaphore was saturated")
		}
	}
}

func TestQUICAuthenticatedStream1Offline503KeepsSessionUsableForStream2(t *testing.T) {
	ResetTransportHints()
	defer ResetTransportHints()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	getCert, _, err := SelfSignedTLS(filepath.Join(t.TempDir(), "relay-tls.key"))
	if err != nil {
		t.Fatal(err)
	}
	const secret = "valid-secret-503-0123456789"
	rl, err := New(Config{
		Mode:   ModeStandalone,
		Secret: secret,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rl.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer rl.Shutdown(context.Background())

	go func() {
		_ = rl.ServeQUIC(ctx, "127.0.0.1:0", &tls.Config{
			MinVersion:     tls.VersionTLS13,
			GetCertificate: getCert,
		})
	}()
	var quicPort int
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if quicPort = int(rl.quicPort.Load()); quicPort > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if quicPort == 0 {
		t.Fatal("QUIC listener did not start")
	}

	insecureTLS := &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true}
	endpoint := "https://127.0.0.1:1"
	onlineHostID := uuid.NewString()
	offlineHostID := uuid.NewString()
	clientID := uuid.NewString()

	hc, err := DialHost(ctx, DialOptions{
		Endpoint:  endpoint,
		QUICPort:  quicPort,
		Ticket:    secret,
		DeviceID:  onlineHostID,
		TLSConfig: insecureTLS,
	})
	if err != nil {
		t.Fatalf("DialHost online: %v", err)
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
				buf := make([]byte, 32)
				if n, err := c.Read(buf); err == nil {
					_, _ = c.Write(buf[:n])
				}
			}(inc.Conn)
		}
	}()

	// Open a QUIC session whose Stream #1 authenticates cleanly but targets an offline host (503).
	qconn, err := dialRelayQUIC(ctx, DialOptions{Endpoint: endpoint, QUICPort: quicPort, TLSConfig: insecureTLS}, 2*time.Second)
	if err != nil {
		t.Fatalf("dialRelayQUIC: %v", err)
	}
	sess := tunnelmux.NewQUICSession(qconn)
	defer sess.Close()

	_, err = openConnectStreamQUIC(ctx, sess, DialOptions{
		Endpoint:     endpoint,
		QUICPort:     quicPort,
		Ticket:       secret,
		DeviceID:     clientID,
		TargetHostID: offlineHostID,
		Protocol:     ProtocolMTLS,
	}, false)
	var connErr ConnectError
	if !errors.As(err, &connErr) || connErr.Status != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 ConnectError on Stream #1, got %T: %v", err, err)
	}

	// Stream #2 on the SAME authenticated QUIC session to the online host MUST succeed!
	st2, err := openConnectStreamQUIC(ctx, sess, DialOptions{
		Endpoint:     endpoint,
		QUICPort:     quicPort,
		Ticket:       secret,
		DeviceID:     clientID,
		TargetHostID: onlineHostID,
		Protocol:     ProtocolMTLS,
	}, false)
	if err != nil {
		t.Fatalf("Stream #2 after Stream #1 503 failed: %v", err)
	}
	defer st2.Close()
	if _, err := st2.Write([]byte("ok-after-503")); err != nil {
		t.Fatalf("write st2: %v", err)
	}
	buf := make([]byte, len("ok-after-503"))
	if _, err := io.ReadFull(st2, buf); err != nil {
		t.Fatalf("read st2: %v", err)
	}
	if string(buf) != "ok-after-503" {
		t.Fatalf("st2 got %q, want ok-after-503", string(buf))
	}

	// 2. Verify dropbox ReplaceKey only supersedes items of matching Kind.
	dbx, err := newDropboxStore(t.TempDir(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	accID := uuid.NewString()
	slotHex := strings.Repeat("cd", 32)
	if _, _, err := dbx.Put(accID, onlineHostID, clientID, "mailbox", slotHex, []byte("mail-v1")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dbx.Put(accID, onlineHostID, clientID, "cursor", slotHex, []byte("cursor-v1")); err != nil {
		t.Fatal(err)
	}
	if items := dbx.List(accID, onlineHostID); len(items) != 2 {
		t.Fatalf("expected cursor put not to supersede mailbox item with same ReplaceKey, got %d items", len(items))
	}
	if _, _, err := dbx.Put(accID, onlineHostID, clientID, "mailbox", slotHex, []byte("mail-v2")); err != nil {
		t.Fatal(err)
	}
	if items := dbx.List(accID, onlineHostID); len(items) != 2 {
		t.Fatalf("expected matching-kind mailbox put to supersede only mailbox item, got %d items", len(items))
	}
}

func TestPooledQUICConnCloseUnblocksReadWithoutClosingPool(t *testing.T) {
	ResetTransportHints()
	defer ResetTransportHints()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	getCert, _, err := SelfSignedTLS(filepath.Join(t.TempDir(), "relay-tls.key"))
	if err != nil {
		t.Fatal(err)
	}
	const secret = "valid-secret-pooled-close-012345"
	rl, err := New(Config{
		Mode:   ModeStandalone,
		Secret: secret,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rl.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer rl.Shutdown(context.Background())

	go func() {
		_ = rl.ServeQUIC(ctx, "127.0.0.1:0", &tls.Config{
			MinVersion:     tls.VersionTLS13,
			GetCertificate: getCert,
		})
	}()
	var quicPort int
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if quicPort = int(rl.quicPort.Load()); quicPort > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if quicPort == 0 {
		t.Fatal("QUIC listener did not start")
	}

	insecureTLS := &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true}
	endpoint := "https://127.0.0.1:1"
	hostID := uuid.NewString()
	clientID := uuid.NewString()

	hc, err := DialHost(ctx, DialOptions{
		Endpoint:  endpoint,
		QUICPort:  quicPort,
		Ticket:    secret,
		DeviceID:  hostID,
		TLSConfig: insecureTLS,
	})
	if err != nil {
		t.Fatalf("DialHost: %v", err)
	}
	defer hc.Close()
	go hc.RunControlLoop(ctx, nil)

	holdFirst := make(chan struct{})
	defer close(holdFirst)
	go func() {
		for idx := 0; ; idx++ {
			inc, err := hc.AcceptStream()
			if err != nil {
				return
			}
			if idx == 0 {
				// Simulate a silent/stalled host stream that never sends a reply or FIN.
				go func(c net.Conn) {
					defer c.Close()
					<-holdFirst
				}(inc.Conn)
				continue
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 32)
				if n, err := c.Read(buf); err == nil {
					_, _ = c.Write(buf[:n])
				}
			}(inc.Conn)
		}
	}()

	qconn, err := dialRelayQUIC(ctx, DialOptions{Endpoint: endpoint, QUICPort: quicPort, TLSConfig: insecureTLS}, 2*time.Second)
	if err != nil {
		t.Fatalf("dialRelayQUIC: %v", err)
	}
	sess := tunnelmux.NewQUICSession(qconn)
	defer sess.Close()

	ps := &pooledQUICSession{session: sess}
	if !ps.acquire() {
		t.Fatal("failed to acquire pooled QUIC session")
	}
	rawSt1, err := openConnectStreamQUIC(ctx, sess, DialOptions{
		Endpoint:     endpoint,
		QUICPort:     quicPort,
		Ticket:       secret,
		DeviceID:     clientID,
		TargetHostID: hostID,
		Protocol:     ProtocolMTLS,
	}, false)
	if err != nil {
		t.Fatalf("open stream 1: %v", err)
	}
	st1 := &pooledQUICConn{Conn: rawSt1, ps: ps}

	readDone := make(chan error, 1)
	go func() {
		var buf [32]byte
		_, rerr := st1.Read(buf[:])
		readDone <- rerr
	}()
	time.Sleep(30 * time.Millisecond)

	start := time.Now()
	_ = st1.Close()
	select {
	case rerr := <-readDone:
		if rerr == nil {
			t.Fatal("expected blocked Read on pooledQUICConn to return error after Close()")
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("pooledQUICConn.Close() took %v to unblock Read()", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pooledQUICConn.Close() hung blocked Read() until QUIC idle timeout")
	}

	// Underlying pooled QUIC session must remain alive and reusable for subsequent streams.
	if !ps.acquire() {
		t.Fatal("pooled QUIC session was unexpectedly retired")
	}
	rawSt2, err := openConnectStreamQUIC(ctx, sess, DialOptions{
		Endpoint:     endpoint,
		QUICPort:     quicPort,
		Ticket:       secret,
		DeviceID:     clientID,
		TargetHostID: hostID,
		Protocol:     ProtocolMTLS,
	}, false)
	if err != nil {
		t.Fatalf("open stream 2 on same pooled QUIC session: %v", err)
	}
	st2 := &pooledQUICConn{Conn: rawSt2, ps: ps}
	defer st2.Close()

	// A user reconnecting another host must get a fresh session without
	// cutting off this already established transfer on the same Relay.
	key := quicPoolKey{endpoint: endpoint, port: quicPort}
	clientQUICPool.putEntry(key, ps)
	ResetIdleTransportHints()
	if clientQUICPool.get(key) != nil {
		t.Fatal("reconnect did not clear the pooled session")
	}
	if _, err := st2.Write([]byte("pool-still-alive")); err != nil {
		t.Fatalf("write st2: %v", err)
	}
	buf := make([]byte, len("pool-still-alive"))
	if _, err := io.ReadFull(st2, buf); err != nil {
		t.Fatalf("read st2: %v", err)
	}
	if string(buf) != "pool-still-alive" {
		t.Fatalf("st2 got %q, want pool-still-alive", string(buf))
	}
	_ = st2.Close()
	select {
	case <-sess.CloseChan():
	case <-time.After(time.Second):
		t.Fatal("last stream did not release the retired session")
	}
}

func TestDropboxWakeCoalescesWhileHostWriterIsBusy(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	key := hostKey{accountID: "account", hostID: "host"}
	h := &hostTunnel{ctrl: tunnelmux.NewControlConn(a), dropboxWake: make(chan int, 1)}
	r := &Relay{hosts: map[hostKey]*hostTunnel{key: h}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for pending := 1; pending <= 1000; pending++ {
			r.notifyHostDropbox(key.accountID, key.hostID, pending)
		}
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("uploads blocked behind stalled notice writer")
	}
	if len(h.dropboxWake) != 1 || <-h.dropboxWake <= 0 {
		t.Fatal("expected one pending drain wake")
	}
	r.notifyHostDropbox(key.accountID, key.hostID, 2)
	if len(h.dropboxWake) != 1 {
		t.Fatal("lost wake after drain")
	}
}
