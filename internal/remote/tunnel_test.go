package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"lever/internal/app"
	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/tunnelmux"
)

func TestResolveHubQUICPortSkipsProxyAndCachesProbe(t *testing.T) {
	var hits atomic.Int32
	var failProbe atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/me" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		if failProbe.Load() {
			http.Error(w, "upstream busy", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"quicPort": 8443})
	}))
	defer srv.Close()

	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	pin := p.CertSPKIPin(srv.Certificate())
	st := p.ClientState{
		Origin: srv.URL,
		Key:    priv,
		Membership: p.Membership{
			Hub:      p.Identity{ID: p.NewID()},
			SpaceID:  p.NewID(),
			UserID:   "u1",
			DeviceID: p.NewID(),
			Role:     p.Executor,
			Token:    p.Token(),
			TLSPin:   pin,
		},
	}

	origProxy := originProxyFunc
	origCacheTTL := hubQUICProbeCacheTTL
	origFailBackoff := hubQUICProbeFailBackoff
	t.Cleanup(func() {
		originProxyFunc = origProxy
		hubQUICProbeCacheTTL = origCacheTTL
		hubQUICProbeFailBackoff = origFailBackoff
	})

	// 1. When an HTTP proxy is configured for the Hub origin, UDP QUIC probing is skipped completely.
	proxyURL, _ := url.Parse("http://127.0.0.1:18118")
	originProxyFunc = func(*http.Request) (*url.URL, error) { return proxyURL, nil }
	conn := &connection{state: st}
	if got := resolveHubQUICPort(t.Context(), conn); got != 0 {
		t.Fatalf("expected quicPort=0 behind HTTP proxy, got %d", got)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 /api/me probes behind HTTP proxy, got %d", hits.Load())
	}

	// 2. Without a proxy, /api/me is probed once and cached across subsequent reconnects.
	originProxyFunc = func(*http.Request) (*url.URL, error) { return nil, nil }
	hubQUICProbeCacheTTL = time.Minute
	if got := resolveHubQUICPort(t.Context(), conn); got != 8443 {
		t.Fatalf("expected quicPort=8443, got %d", got)
	}
	if got := resolveHubQUICPort(t.Context(), conn); got != 8443 {
		t.Fatalf("expected cached quicPort=8443, got %d", got)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected cached /api/me probe (1 hit), got %d", hits.Load())
	}

	// 3. When a probe fails, cache backs off instead of blocking every reconnect immediately.
	failProbe.Store(true)
	conn.quicNextCheck = time.Time{}
	hubQUICProbeFailBackoff = time.Minute
	if got := resolveHubQUICPort(t.Context(), conn); got != 0 {
		t.Fatalf("expected quicPort=0 on failed probe, got %d", got)
	}
	if got := resolveHubQUICPort(t.Context(), conn); got != 0 {
		t.Fatalf("expected backed-off quicPort=0, got %d", got)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected 1 failed probe + backoff (2 total hits), got %d", hits.Load())
	}
}

func TestHostSyncExitsOnSilentHubControlStream(t *testing.T) {
	origReadTimeout := hubTunnelReadTimeout
	hubTunnelReadTimeout = 200 * time.Millisecond
	t.Cleanup(func() { hubTunnelReadTimeout = origReadTimeout })

	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	hubID := p.NewID()
	spaceID := p.NewID()
	deviceID := p.NewID()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	token := p.Token()

	serverDone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws/tunnel" {
			http.NotFound(w, r)
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		nc := tunnelmux.WebSocketNetConn(r.Context(), ws)
		defer nc.Close()
		sess, err := tunnelmux.NewSMUXClient(nc)
		if err != nil {
			return
		}
		defer sess.Close()
		stream, err := sess.OpenStream(r.Context())
		if err != nil {
			return
		}
		defer stream.Close()
		ctrl := tunnelmux.NewControlConn(stream)
		_ = ctrl.WriteFrame(p.Frame{
			Type:     "hello",
			Protocol: p.Version,
			SpaceID:  spaceID,
			DeviceID: deviceID,
			Policy:   1,
		})
		// Stay completely silent until the client disconnects or test ends.
		select {
		case <-sess.CloseChan():
		case <-serverDone:
		}
	}))
	defer func() {
		close(serverDone)
		srv.CloseClientConnections()
		srv.Close()
	}()

	h := &Host{
		App:           a,
		clients:       map[model.SharedScope]*connection{},
		nodesChanged:  make(chan struct{}, 1),
		configChanged: make(chan struct{}, 1),
	}
	c := &connection{
		state: p.ClientState{
			Origin: srv.URL,
			Key:    priv,
			Membership: p.Membership{
				Hub:      p.Identity{ID: hubID},
				SpaceID:  spaceID,
				UserID:   "u1",
				DeviceID: deviceID,
				Role:     p.Controller,
				Token:    token,
			},
		},
		policyCh: make(chan p.Frame, 1),
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	start := time.Now()
	err = h.sync(ctx, c)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected h.sync to exit with read timeout error on silent Hub")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected h.sync to detect silent Hub quickly, took %v (err=%v)", elapsed, err)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "timeout") && !strings.Contains(strings.ToLower(err.Error()), "deadline") {
		t.Fatalf("expected timeout/deadline error from silent Hub, got %v", err)
	}
}
