package multinode

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/coder/websocket"
	"lever/internal/device"
	p "lever/internal/remoteproto"
)

func TestMobileBrowserScopedListener(t *testing.T) {
	const id = "mac-host"
	st := Status{NodeDescriptor: p.NodeDescriptor{
		NodeID: id, Platform: "darwin", Online: true, AccessLevel: p.AccessAdmin,
		ProtocolVersion: p.Version, MinCompatibleProtocol: p.Version,
		Features: []string{p.FeaturePeer, p.FeatureRemoteBrowser},
	}, Route: "lan"}
	n := &Node{status: st}
	dir := &MobileDirectory{nodes: map[string]*Node{id: n}}
	var browser MobileBrowser
	defer browser.Close()

	// Must reject non-admin, offline, read-only, revoked, draining, or missing feature.
	for _, mutate := range []func(*Status){
		func(s *Status) { s.AccessLevel = p.AccessWorkspace },
		func(s *Status) { s.Online = false },
		func(s *Status) { s.Features = []string{p.FeaturePeer} },
		func(s *Status) { s.ReadOnlyFS = true },
		func(s *Status) { s.Revoked = true },
		func(s *Status) { s.Draining = true },
	} {
		n.status = st
		mutate(&n.status)
		if _, err := browser.Open(dir, BrowserStreamRequest{Node: id, SessionID: "s1", Ensure: true}); err == nil {
			t.Fatalf("expected error for ineligible node: %+v", n.status)
		}
	}

	n.status = st
	raw, err := browser.Open(dir, BrowserStreamRequest{Node: id, SessionID: "s1", Ensure: true})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Path != "/browser" || u.Hostname() != "127.0.0.1" || u.Query().Get("token") == "" {
		t.Fatalf("invalid browser listener url: %q", raw)
	}
	port, _ := strconv.Atoi(u.Port())
	if !device.IsInternalPort(port) {
		t.Fatal("browser listener port should be marked internal")
	}

	denied := func(target, origin string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		header := http.Header{}
		if origin != "" {
			header.Set("Origin", origin)
		}
		ws, resp, err := websocket.Dial(ctx, target, &websocket.DialOptions{HTTPHeader: header})
		if ws != nil {
			ws.CloseNow()
		}
		if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for invalid browser handshake target=%s origin=%q", target, origin)
		}
	}

	// Browser loopback requires empty Origin and valid token.
	denied(raw, "http://evil.example")
	denied("ws://"+u.Host+"/browser?token=wrong", "")

	// Revocation before handshake must reject even with valid token.
	n.mu.Lock()
	n.status.Revoked = true
	n.mu.Unlock()
	denied(raw, "")

	browser.CloseHost(u.Host)
	if device.IsInternalPort(port) {
		t.Fatal("browser listener leaked after CloseHost")
	}
}
