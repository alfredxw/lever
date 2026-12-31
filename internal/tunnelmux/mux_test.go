package tunnelmux

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func testTLSConfig(t *testing.T) *tls.Config {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{
		Certificates:       []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		InsecureSkipVerify: true,
	}
}

type heldMuxWrite struct {
	net.Conn
	hold            atomic.Bool
	started, resume chan struct{}
}

func (c *heldMuxWrite) Write(data []byte) (int, error) {
	if c.hold.Swap(false) {
		close(c.started)
		<-c.resume
	}
	return c.Conn.Write(data)
}

// A timed-out write frees its caller to reuse the slice immediately. A busy
// sibling stream must not send bytes from that slice after the timeout.
func TestSMUXWriteTimeoutReleasesBuffer(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	conn := &heldMuxWrite{Conn: a, started: make(chan struct{}), resume: make(chan struct{})}
	client, err := NewSMUXClient(conn)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server, err := NewSMUXServer(b)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	open := func() (net.Conn, net.Conn) {
		t.Helper()
		outgoing, err := client.OpenStream(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		incoming, err := server.Accept()
		if err != nil {
			t.Fatal(err)
		}
		return outgoing, incoming
	}
	blocker, _ := open()
	out, in := open()
	conn.hold.Store(true)
	go func() { _, _ = blocker.Write([]byte("pause")) }()
	select {
	case <-conn.started:
	case <-time.After(3 * time.Second):
		close(conn.resume)
		t.Fatal("first stream did not start writing")
	}
	buf := []byte("old")
	_ = out.SetWriteDeadline(time.Now().Add(50 * time.Millisecond))
	n, err := out.Write(buf)
	copy(buf, "BAD")
	close(conn.resume)
	if n != 0 || err == nil {
		t.Fatalf("blocked Write = %d, %v", n, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	_ = out.SetWriteDeadline(deadline)
	_ = in.SetReadDeadline(deadline)
	if _, err := out.Write([]byte("new")); err != nil {
		t.Fatal(err)
	}
	var got [3]byte
	if _, err := io.ReadFull(in, got[:]); err != nil {
		t.Fatal(err)
	}
	if string(got[:]) != "new" {
		t.Fatalf("received %q after timeout, want new", got)
	}
}

func TestSMUXControlAndStreams(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	client, err := NewSMUXClient(c1)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server, err := NewSMUXServer(c2)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	errCh := make(chan error, 1)
	go func() {
		st, err := server.Accept()
		if err != nil {
			errCh <- err
			return
		}
		defer st.Close()
		ctrl := NewControlConn(st)
		var msg map[string]string
		if err := ctrl.ReadFrame(&msg); err != nil {
			errCh <- err
			return
		}
		errCh <- ctrl.WriteFrame(map[string]string{"echo": msg["hello"]})
	}()

	st, err := client.OpenStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctrl := NewControlConn(st)
	if err := ctrl.WriteFrame(map[string]string{"hello": "smux"}); err != nil {
		t.Fatal(err)
	}
	var reply map[string]string
	if err := ctrl.ReadFrame(&reply); err != nil {
		t.Fatal(err)
	}
	if reply["echo"] != "smux" {
		t.Fatalf("unexpected reply: %v", reply)
	}
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
}

func TestQUICSessionStreams(t *testing.T) {
	tlsCfg := testTLSConfig(t)
	ln, err := ListenQUICProtos("127.0.0.1:0", tlsCfg, []string{"lever-test/1"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	done := make(chan error, 1)
	go func() {
		conn, err := ln.Accept(t.Context())
		if err != nil {
			done <- err
			return
		}
		sess := NewQUICSession(conn)
		defer sess.Close()
		st, err := sess.Accept()
		if err != nil {
			done <- err
			return
		}
		defer st.Close()
		buf, err := io.ReadAll(st)
		if err != nil {
			done <- err
			return
		}
		if string(buf) != "ping-quic" {
			done <- io.ErrUnexpectedEOF
			return
		}
		done <- nil
	}()

	conn, err := DialQUICProto(t.Context(), ln.Addr().String(), tlsCfg, "lever-test/1")
	if err != nil {
		t.Fatal(err)
	}
	sess := NewQUICSession(conn)
	defer sess.Close()
	if sess.Transport() != "quic" {
		t.Fatalf("expected quic transport, got %s", sess.Transport())
	}
	st, err := sess.OpenStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Write([]byte("ping-quic")); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestWebSocketNetConnFastCloseOnStalledPeer(t *testing.T) {
	hold := make(chan struct{})
	defer close(hold)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		// Never read or reply to a close frame, simulating a half-open dead tunnel.
		<-hold
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ws, _, err := websocket.Dial(t.Context(), wsURL, nil)
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	conn := WebSocketNetConn(t.Context(), ws)
	start := time.Now()
	_ = conn.Close()
	if elapsed := time.Since(start); elapsed > 1*time.Second {
		t.Fatalf("WebSocketNetConn.Close() blocked for %v on stalled peer (expected fast abort)", elapsed)
	}
}

func TestControlConnReadFrameLimitRejectsOversizedAndAvoidsEagerAlloc(t *testing.T) {
	// 1. Header declaring length > maxBytes is rejected immediately without reading body.
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	go func() {
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], 32<<10)
		_, _ = c1.Write(hdr[:])
	}()
	var out map[string]any
	if err := NewControlConn(c2).ReadFrameLimit(&out, 16<<10); err == nil {
		t.Fatal("expected ReadFrameLimit to reject frame exceeding maxBytes")
	}

	// 2. Header declaring maxControlFrame (4 MiB) followed by immediate EOF must NOT
	// eagerly allocate 4 MiB before bytes arrive.
	a1, a2 := net.Pipe()
	go func() {
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], maxControlFrame)
		_, _ = a1.Write(hdr[:])
		_ = a1.Close()
	}()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	err := NewControlConn(a2).ReadFrame(&out)
	_ = a2.Close()
	runtime.ReadMemStats(&after)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected io.ErrUnexpectedEOF on truncated 4MiB header, got %v", err)
	}
	if delta := after.TotalAlloc - before.TotalAlloc; delta >= 1<<20 {
		t.Fatalf("ReadFrame eagerly allocated %d bytes for an empty 4MiB length prefix", delta)
	}
}

func TestQUICStreamConnCloseUnblocksConcurrentReadAndWrite(t *testing.T) {
	tlsCfg := testTLSConfig(t)
	ln, err := ListenQUICProtos("127.0.0.1:0", tlsCfg, []string{"lever-test/1"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	holdServerStreams := make(chan struct{})
	defer close(holdServerStreams)

	halfCloseReqCh := make(chan string, 1)
	go func() {
		conn, err := ln.Accept(t.Context())
		if err != nil {
			return
		}
		sess := NewQUICSession(conn)
		defer sess.Close()
		for i := 0; i < 3; i++ {
			st, err := sess.Accept()
			if err != nil {
				return
			}
			switch i {
			case 0:
				// Verify CloseWrite half-close delivers request cleanly while allowing reply.
				go func(c net.Conn) {
					defer c.Close()
					req, rerr := io.ReadAll(c)
					if rerr != nil {
						return
					}
					halfCloseReqCh <- string(req)
					_, _ = c.Write([]byte("half-close-resp"))
				}(st)
			case 1, 2:
				// Hold streams open without reading or writing to simulate a stalled peer
				// while keeping the underlying *quic.Conn` alive.
				go func(c net.Conn) {
					defer c.Close()
					<-holdServerStreams
				}(st)
			}
		}
		<-holdServerStreams
	}()

	conn, err := DialQUICProto(t.Context(), ln.Addr().String(), tlsCfg, "lever-test/1")
	if err != nil {
		t.Fatal(err)
	}
	sess := NewQUICSession(conn)
	defer sess.Close()

	// 1. CloseWrite() must preserve TCP-style send-only half-close semantics.
	hcSt, err := sess.OpenStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	hc, ok := hcSt.(interface{ CloseWrite() error })
	if !ok {
		t.Fatal("expected quicStreamConn to implement CloseWrite()")
	}
	if _, err := hcSt.Write([]byte("half-close-req")); err != nil {
		t.Fatal(err)
	}
	if err := hc.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite: %v", err)
	}
	resp, err := io.ReadAll(hcSt)
	_ = hcSt.Close()
	if err != nil {
		t.Fatalf("read after CloseWrite: %v", err)
	}
	if string(resp) != "half-close-resp" {
		t.Fatalf("got reply %q, want half-close-resp", string(resp))
	}
	select {
	case gotReq := <-halfCloseReqCh:
		if gotReq != "half-close-req" {
			t.Fatalf("server got %q, want half-close-req", gotReq)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server to observe half-close EOF")
	}

	// 2. Close() must immediately unblock a concurrent Read with no deadline while
	//    the underlying QUIC session remains open.
	readSt, err := sess.OpenStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readSt.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	readDone := make(chan error, 1)
	go func() {
		var buf [16]byte
		_, rerr := readSt.Read(buf[:])
		readDone <- rerr
	}()
	time.Sleep(30 * time.Millisecond)
	start := time.Now()
	_ = readSt.Close()
	select {
	case rerr := <-readDone:
		if rerr == nil {
			t.Fatal("expected blocked Read to return error after Close()")
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("blocked Read took %v to unblock after Close()", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("quicStreamConn.Close() failed to unblock concurrent Read()")
	}

	// 3. Close() must immediately unblock a concurrent Write stalled on stream flow control.
	writeSt, err := sess.OpenStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	bigPayload := make([]byte, 3<<20) // > InitialStreamReceiveWindow (1 MiB)
	writeDone := make(chan error, 1)
	go func() {
		_, werr := writeSt.Write(bigPayload)
		writeDone <- werr
	}()
	time.Sleep(50 * time.Millisecond)
	start = time.Now()
	_ = writeSt.Close()
	select {
	case werr := <-writeDone:
		if werr == nil {
			t.Fatal("expected stalled Write to return error after Close()")
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("stalled Write took %v to unblock after Close()", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("quicStreamConn.Close() failed to unblock concurrent Write()")
	}
}

func TestControlFrameTimeoutIncludesQueue(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := NewControlConn(a)
	first := make(chan error, 1)
	go func() { first <- c.WriteFrameWithTimeout("first", 3*time.Second) }()
	var prefix [1]byte
	if _, err := io.ReadFull(b, prefix[:]); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := c.WriteFrameWithTimeout("queued", 25*time.Millisecond); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("queued write: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("queue timeout took %s", elapsed)
	}
	// The timeout must not truncate the in-progress frame.
	if _, err := io.ReadFull(b, make([]byte, 3+len(`"first"`))); err != nil {
		t.Fatal(err)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
}
