package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pion/turn/v5"
	"lever/internal/relay"
)

func TestTURNDesktopPair(t *testing.T) {
	service := &desktopTURN{}
	if err := service.start("127.0.0.1", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer service.server.Close()
	cfg := relay.Config{Mode: relay.ModeStandalone, Secret: "standalone-local-test-secret-123456", IssueTURN: service.issue}
	r, err := relay.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer r.Shutdown(context.Background())
	server := httptest.NewServer(r.Handler())
	defer server.Close()
	type grant = relay.TURNCredentials
	issue := func(secret string, want int) grant {
		t.Helper()
		req := httptest.NewRequest("POST", "/relay/v1/turn", nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("X-Lever-Device-ID", "computer")
		w := httptest.NewRecorder()
		r.Handler().ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("issue: got %d want %d, %s", w.Code, want, w.Body)
		}
		var g grant
		if want == 200 && json.Unmarshal(w.Body.Bytes(), &g) != nil {
			t.Fatal("invalid ICE grant")
		}
		return g
	}
	issue("wrong", 401)
	issue(cfg.Secret, 403)
	hc, err := relay.DialHost(t.Context(), relay.DialOptions{Endpoint: server.URL, Ticket: cfg.Secret, DeviceID: "computer"})
	if err != nil {
		t.Fatal(err)
	}
	defer hc.Close()
	creds := issue(cfg.Secret, 200)
	allocate := func(c relay.TURNUser, tcp bool) net.PacketConn {
		t.Helper()
		var sock net.PacketConn
		if tcp {
			conn, err := net.DialTimeout("tcp", creds.Endpoint, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			sock = turn.NewSTUNConn(conn)
		} else {
			conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			sock = conn
		}
		t.Cleanup(func() { sock.Close() })
		client, err := turn.NewClient(&turn.ClientConfig{Conn: sock, TURNServerAddr: creds.Endpoint, Username: c.Username, Password: c.Credential})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(client.Close)
		if err = client.Listen(); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		conn, err := client.AllocateWithContext(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	a, b := allocate(creds.Host, false), allocate(creds.Viewer, true)
	other := allocate(issue(cfg.Secret, 200).Viewer, false)
	sameRole := allocate(creds.Host, false)
	for _, pair := range [][2]net.PacketConn{{a, b}, {b, a}, {other, a}, {a, other}, {a, sameRole}, {sameRole, a}} {
		if _, err = pair[0].WriteTo([]byte("hello"), pair[1].LocalAddr()); err != nil {
			t.Fatal(err)
		}
	}
	var buf [64]byte
	b.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err = a.WriteTo([]byte("payload"), b.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	for {
		n, addr, e := b.ReadFrom(buf[:])
		if e != nil {
			t.Fatal(e)
		}
		if addr.String() != a.LocalAddr().String() {
			t.Fatal("wrong source")
		}
		if string(buf[:n]) == "payload" {
			break
		}
	}
	for _, blocked := range []net.PacketConn{other, sameRole} {
		blocked.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
		if n, _, _ := blocked.ReadFrom(buf[:]); n > 0 {
			t.Fatal("cross-session or same-role TURN traffic")
		}
	}
}
