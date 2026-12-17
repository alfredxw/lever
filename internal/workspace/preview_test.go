package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"lever/internal/device"
)

func TestLoopbackPreviewURLGuard(t *testing.T) {
	allowed := []string{
		"http://localhost:5173",
		"http://127.0.0.1:3000/app",
		"https://[::1]:8443",
		"http://sub.localhost:8080",
		"about:blank",
	}
	for _, u := range allowed {
		if !IsLoopbackPreviewURL(u) {
			t.Errorf("expected allowed loopback URL: %q", u)
		}
	}
	blocked := []string{
		"http://192.0.2.1/latest/meta-data/",
		"https://example.com",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"http://198.51.100.1:8080",
	}
	for _, u := range blocked {
		if IsLoopbackPreviewURL(u) {
			t.Errorf("expected blocked non-loopback URL: %q", u)
		}
	}

	unreg := device.RegisterInternalPort(54321)
	if IsLoopbackPreviewURL("http://127.0.0.1:54321/json/list") {
		t.Errorf("expected registered internal port 54321 to be blocked")
	}
	unreg()
	if !IsLoopbackPreviewURL("http://127.0.0.1:54321/json/list") {
		t.Errorf("expected unregistered port 54321 to be allowed again")
	}
}

func TestRewritePreviewLoopbackTarget(t *testing.T) {
	if got := rewritePreviewLoopbackTarget("http://localhost:5173/app?q=1", device.LoopbackHostIPv6); got != "http://[::1]:5173/app?q=1" {
		t.Fatalf("IPv6 rewrite = %q, want http://[::1]:5173/app?q=1", got)
	}
	if got := rewritePreviewLoopbackTarget("http://localhost:5173/app?q=1", device.LoopbackHostIPv4); got != "http://localhost:5173/app?q=1" {
		t.Fatalf("IPv4 must preserve localhost, got %q", got)
	}
	if got := rewritePreviewLoopbackTarget("http://127.0.0.1:5173/app", device.LoopbackHostIPv6); got != "http://127.0.0.1:5173/app" {
		t.Fatalf("explicit IPv4 literal must not be rewritten, got %q", got)
	}
}

func TestServeRemotePreviewRejectsUnauthorizedPort(t *testing.T) {
	errCh := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			errCh <- err
			return
		}
		defer ws.CloseNow()
		errCh <- ServeRemotePreviewWithOptions(r.Context(), ws, "http://127.0.0.1:2375/version", 800, 600, PreviewOptions{
			AuthorizePort: func(_ context.Context, port int) (string, bool, string) {
				if port == 2375 {
					return "", false, "Port belongs to a sensitive local daemon and is not exposed"
				}
				return device.LoopbackHostIPv4, true, ""
			},
		})
	}))
	defer srv.Close()

	wsURL := "ws" + srv.URL[len("http"):]
	ws, _, err := websocket.Dial(t.Context(), wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()

	_, raw, err := ws.Read(t.Context())
	if err != nil {
		t.Fatalf("expected error frame from rejected preview: %v", err)
	}
	var msg previewServerMsg
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("decode error frame: %v", err)
	}
	if msg.Type != "error" || !strings.Contains(msg.Error, "sensitive local daemon") {
		t.Fatalf("unexpected preview error message: %+v", msg)
	}
	if serveErr := <-errCh; serveErr == nil || errors.Is(serveErr, context.Canceled) {
		t.Fatalf("expected authorization error from ServeRemotePreviewWithOptions, got %v", serveErr)
	}
}
