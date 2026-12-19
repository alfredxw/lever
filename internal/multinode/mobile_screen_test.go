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

func TestMobileScreenScopedListener(t *testing.T) {
	const id = "desktop"
	st := Status{NodeDescriptor: p.NodeDescriptor{
		NodeID: id, Platform: "darwin", Online: true, AccessLevel: p.AccessAdmin,
		ProtocolVersion: p.Version, MinCompatibleProtocol: p.Version,
		Features: []string{p.FeaturePeer, p.FeatureDesktop},
	}, Route: "lan"}
	n := &Node{status: st}
	dir := &MobileDirectory{nodes: map[string]*Node{id: n}}
	var screen MobileScreen
	defer screen.Close()
	for _, change := range []func(*Status){
		func(s *Status) { s.AccessLevel = p.AccessWorkspace },
		func(s *Status) { s.Platform = "windows" },
		func(s *Status) { s.Online = false },
		func(s *Status) { s.Route = "via" },
		func(s *Status) { s.Features = nil },
		func(s *Status) { s.ReadOnlyFS = true },
		func(s *Status) { s.Revoked = true },
		func(s *Status) { s.Draining = true },
	} {
		n.status = st
		change(&n.status)
		if _, err := screen.Open(dir, id); err == nil {
			t.Fatalf("opened with ineligible descriptor: %+v", n.status)
		}
	}
	n.status = st
	open := func() *url.URL {
		t.Helper()
		raw, err := screen.Open(dir, id)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() != "127.0.0.1" || u.Query().Get("token") == "" {
			t.Fatal("invalid listener")
		}
		return u
	}
	previous := open()
	current := open()
	screen.CloseHost(previous.Host)
	port, _ := strconv.Atoi(current.Port())
	if !device.IsInternalPort(port) {
		t.Fatal("screen listener is shareable or was closed by an old view")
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
			t.Fatal("unexpected result for an invalid local handshake")
		}
	}
	origin := "http://" + current.Host
	denied(current.String(), "")
	denied(current.String(), "http://"+previous.Host)
	denied("ws://"+current.Host+"/screen?token=invalid", origin)
	n.mu.Lock()
	n.status.AccessLevel = p.AccessWorkspace
	n.mu.Unlock()
	denied(current.String(), origin)
	screen.CloseHost(current.Host)
	if device.IsInternalPort(port) {
		t.Fatal("screen listener leaked after dismissal")
	}

	// The embedded desktop keeps its original loopback origin even when
	// its one-shot media listener changes. System login has a different origin.
	n.mu.Lock()
	n.status = st
	n.status.Platform = "windows"
	n.status.ReadOnlyFS = true
	n.mu.Unlock()
	raw, err := screen.OpenStream(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Path != "/desktop" || u.Hostname() != "127.0.0.1" || u.Query().Get("token") == "" {
		t.Fatal("invalid picture stream listener")
	}
	denied(raw, "")
	denied(raw, "http://"+u.Host)
	denied("ws://"+u.Host+"/desktop?token=wrong", "http://127.0.0.1")
	denied("ws://"+u.Host+"/screen?"+u.RawQuery, "http://127.0.0.1")
	n.mu.Lock()
	n.status.Revoked = true
	n.mu.Unlock()
	denied(raw, "http://127.0.0.1")
	if _, err := screen.OpenStream(dir, id); err == nil {
		t.Fatal("opened a new stream after controller revocation")
	}
	screen.CloseHost(u.Host)
	port, _ = strconv.Atoi(u.Port())
	if device.IsInternalPort(port) {
		t.Fatal("picture stream listener leaked after dismissal")
	}
}
