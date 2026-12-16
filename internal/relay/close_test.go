package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
