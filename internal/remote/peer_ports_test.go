package remote

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"lever/internal/app"
	"lever/internal/device"
	"lever/internal/model"
	p "lever/internal/remoteproto"
)

func TestPeerPortsPolicyAndSMUXTunnel(t *testing.T) {
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	// Workspace launch.json dev server.
	workDir := t.TempDir()
	wsDev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprintf(w, "<html><title>Workspace App</title><body>%s</body></html>", r.URL.Path)
	}))
	defer wsDev.Close()
	wsURL, _ := url.Parse(wsDev.URL)
	wsPort, _ := strconv.Atoi(wsURL.Port())

	if err := os.MkdirAll(filepath.Join(workDir, ".lever"), 0o700); err != nil {
		t.Fatal(err)
	}
	launchJSON := fmt.Sprintf(`{"configurations":[{"name":"App","command":"pnpm dev","port":%d}]}`, wsPort)
	if err := os.WriteFile(filepath.Join(workDir, ".lever", "launch.json"), []byte(launchJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	prov, err := a.SaveProvider(ctx, app.ProviderInput{
		Provider: model.Provider{
			PluginID:       "lever.codex",
			ContributionID: "codex",
			Type:           "codex",
			Name:           "Peer Port Runtime",
			Enabled:        true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SaveAgent(ctx, model.Agent{
		Name: "Peer Port Agent",
		Profile: model.Profile{
			Provider: prov.ID,
			Scope:    model.Scope{Roots: []model.Root{{Path: workDir}}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// External HTTP dev server returning 500 (e.g. build error overlay).
	extDev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprintf(w, "<html><title>Build Error</title><body>%s</body></html>", r.URL.Path)
	}))
	defer extDev.Close()
	extURL, _ := url.Parse(extDev.URL)
	extPort, _ := strconv.Atoi(extURL.Port())

	h := &Host{App: a}
	adminReq := &peerRequest{host: h, policy: peerPolicy{level: p.AccessAdmin}}
	wsReq := &peerRequest{host: h, policy: peerPolicy{level: p.AccessWorkspace}}

	// 1. Sensitive daemon port (2375) must be rejected by probePort for both levels.
	for _, tc := range []struct {
		name string
		q    *peerRequest
	}{
		{"admin", adminReq},
		{"workspace", wsReq},
	} {
		req := httptest.NewRequest(http.MethodPost, "/peer/v1/ports/2375/probe", nil)
		req.SetPathValue("port", "2375")
		if _, err := tc.q.probePort(httptest.NewRecorder(), req); err == nil {
			t.Fatalf("%s: expected 403 probing sensitive port 2375", tc.name)
		} else {
			var ae *app.Error
			if !errors.As(err, &ae) || ae.Status != 403 {
				t.Fatalf("%s: expected 403 app.Error, got %v", tc.name, err)
			}
		}
	}

	// 2. AccessWorkspace is denied probing unrelated external port, allowed on launch.json port.
	extProbeReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/peer/v1/ports/%d/probe", extPort), nil)
	extProbeReq.SetPathValue("port", strconv.Itoa(extPort))
	if _, err := wsReq.probePort(httptest.NewRecorder(), extProbeReq); err == nil {
		t.Fatalf("workspace peer must not probe unrelated external port %d", extPort)
	}
	wsProbeReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/peer/v1/ports/%d/probe", wsPort), nil)
	wsProbeReq.SetPathValue("port", strconv.Itoa(wsPort))
	gotWSProbe, err := wsReq.probePort(httptest.NewRecorder(), wsProbeReq)
	if err != nil {
		t.Fatalf("workspace peer probe on launch.json port failed: %v", err)
	}
	if dp, ok := gotWSProbe.(model.DiscoveredPort); !ok || !dp.HTTP || dp.Title != "Workspace App" {
		t.Fatalf("unexpected workspace probe result: %#v", gotWSProbe)
	}

	// 3. AccessAdmin probes external 500 dev server cleanly, unless registered as internal.
	gotAdminProbe, err := adminReq.probePort(httptest.NewRecorder(), extProbeReq)
	if err != nil {
		t.Fatalf("admin peer probe on external 500 dev server failed: %v", err)
	}
	if dp, ok := gotAdminProbe.(model.DiscoveredPort); !ok || !dp.HTTP || dp.Title != "Build Error" {
		t.Fatalf("unexpected admin probe result: %#v", gotAdminProbe)
	}

	unregInternal := device.RegisterInternalPort(extPort)
	if _, err := adminReq.probePort(httptest.NewRecorder(), extProbeReq); err == nil {
		unregInternal()
		t.Fatalf("registered internal port %d must be rejected even for admin", extPort)
	}
	unregInternal()

	// 4. End-to-end SMUX multiplexed tunnel over peer connectPort (AccessAdmin -> extPort 500 server).
	tunnelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("port", strconv.Itoa(extPort))
		if _, err := adminReq.connectPort(w, r); err != nil {
			peerError(w, err)
		}
	}))
	defer tunnelSrv.Close()

	wsTunnelURL := "ws" + tunnelSrv.URL[len("http"):]
	mux := device.NewPortMuxClient(ctx, func(dialCtx context.Context, subprotocols []string) (*websocket.Conn, error) {
		conn, _, err := websocket.Dial(dialCtx, wsTunnelURL, &websocket.DialOptions{Subprotocols: subprotocols})
		return conn, err
	})
	defer mux.Close()

	for i := range 4 {
		stream, err := mux.OpenStream(ctx)
		if err != nil {
			t.Fatalf("SMUX OpenStream %d: %v", i, err)
		}
		path := fmt.Sprintf("/check-%d", i)
		reqText := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n", path)
		if _, err := stream.Write([]byte(reqText)); err != nil {
			_ = stream.Close()
			t.Fatalf("write HTTP request %d: %v", i, err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(stream), nil)
		if err != nil {
			_ = stream.Close()
			t.Fatalf("ReadResponse %d: %v", i, err)
		}
		var bodyBuf [256]byte
		n, _ := resp.Body.Read(bodyBuf[:])
		_ = resp.Body.Close()
		_ = stream.Close()
		if resp.StatusCode != http.StatusInternalServerError || !strings.Contains(string(bodyBuf[:n]), path) {
			t.Fatalf("stream %d response = status %d body %q, want 500 containing %q", i, resp.StatusCode, string(bodyBuf[:n]), path)
		}
	}

	// 5. Remote preview over peer connectPreview must reject sensitive daemon ports (e.g. Docker 2375).
	previewSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := adminReq.connectPreview(w, r); err != nil {
			peerError(w, err)
		}
	}))
	defer previewSrv.Close()

	previewWSURL := "ws" + previewSrv.URL[len("http"):] + "?url=" + url.QueryEscape("http://127.0.0.1:2375/version")
	pws, _, err := websocket.Dial(ctx, previewWSURL, nil)
	if err != nil {
		t.Fatalf("dial preview WS: %v", err)
	}
	defer pws.CloseNow()
	_, frame, err := pws.Read(ctx)
	if err != nil {
		t.Fatalf("read preview error frame: %v", err)
	}
	var msg struct {
		Type  string `json:"type"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(frame, &msg); err != nil {
		t.Fatalf("decode preview error frame: %v", err)
	}
	if msg.Type != "error" || !strings.Contains(msg.Error, "sensitive local daemon") {
		t.Fatalf("expected sensitive daemon rejection on preview, got %+v", msg)
	}
}
