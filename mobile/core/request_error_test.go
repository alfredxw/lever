package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"lever/internal/multinode"
	p "lever/internal/remoteproto"
)

func TestNativeRequestError(t *testing.T) {
	stop := func(cause error) error {
		return fmt.Errorf("request: %w", &url.Error{Op: "Post", URL: "https://relay-peer.invalid/peer/v1/runs/private-id/stop?key=secret", Err: cause})
	}
	for _, tc := range []struct {
		name   string
		err    error
		peer   bool
		zh, en string
		lost   bool
	}{
		{"stop timeout", stop(context.DeadlineExceeded), true, "超时", "timed out", true},
		{"relay reset", stop(io.EOF), false, "连接中断", "interrupted", true},
		{"ssh", &url.Error{Op: "Get", URL: "https://ssh-peer.invalid/host", Err: io.EOF}, false, "连接中断", "interrupted", true},
		{"LAN", &url.Error{Op: "Get", URL: "https://192.0.2.1/peer/v1/files", Err: io.EOF}, false, "连接中断", "interrupted", true},
		{"truncated reply", io.ErrUnexpectedEOF, true, "连接中断", "interrupted", true},
		{"offline", &p.HTTPError{Status: 503, Message: "target device is offline"}, true, "已离线", "offline", false},
		{"host offline", stop(&p.TransportError{Stage: multinode.DisconnectHostOffline}), true, "已离线", "offline", false},
		{"ticket expired", stop(&p.TransportError{Stage: multinode.DisconnectCloudAuthExpired}), true, "重新登录", "sign in", false},
		{"ticket timeout", stop(&p.TransportError{Stage: multinode.DisconnectCloudUnreachable, Err: context.DeadlineExceeded}), true, "云服务", "Lever Cloud", false},
		{"relay unavailable", stop(&p.TransportError{Stage: multinode.DisconnectRelayUnreachable}), true, "中继服务", "relay", false},
		{"canceled", stop(context.Canceled), true, "已取消", "canceled", false},
		{"permission", &p.HTTPError{Status: 403, Message: "denied"}, true, "HTTP 403: denied", "HTTP 403: denied", false},
		{"application", errors.New("message too long"), true, "message too long", "message too long", false},
		{"local EOF", io.EOF, false, "EOF", "EOF", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for locale, want := range map[string]string{"zh-CN": tc.zh, "en-US": tc.en} {
				c := &core{locale: locale}
				got, lost := c.requestError(tc.err, tc.peer)
				if lost != tc.lost || !strings.Contains(got, want) || strings.ContainsAny(got, "/?") || strings.Contains(got, ".invalid") {
					t.Errorf("%s got %q lost=%t, want %q lost=%t", locale, got, lost, want, tc.lost)
				}
			}
		})
	}
}

func TestStopWithLostRelayResponse(t *testing.T) {
	for _, partial := range []bool{false, true} {
		c := newCore()
		st, priv := mobileRelayState()
		host := st.Membership.Hub.ID
		var stops atomic.Int32
		addr, closePeer := startTestPeer(t, host, "Mac", priv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/peer/v1/runs/task/stop" {
				http.NotFound(w, r)
				return
			}
			stops.Add(1)
			if !partial {
				panic(http.ErrAbortHandler)
			}
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, `{"status":`)
		}))
		c.lan.SetLANAvailable(false)
		c.lan.DialCustom = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		}
		c.directory.Refresh(t.Context(), multinode.Accounts{ClientState: st}, &c.lan)
		path := "/api/nodes/" + host + "/runs/task/stop"
		_, _, _, err := c.directory.Request(t.Context(), "", http.MethodPost, path, "{}")
		closePeer()
		node, _ := extractNodeRouteFromPath("", path)
		msg, lost := c.requestError(err, node != "")
		if stops.Load() != 1 || !lost || strings.Contains(msg, "/") {
			t.Errorf("partial=%v stops=%d err=%v message=%q connectionLost=%v", partial, stops.Load(), err, msg, lost)
		}
	}
}
