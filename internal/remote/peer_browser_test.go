package remote

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"lever/internal/app"
	"lever/internal/model"
	p "lever/internal/remoteproto"
)

func TestPeerBrowserRoutesAndSecurity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX CLI fixture")
	}
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PWTEST_SERVER_REGISTRY", t.TempDir())
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "playwright-cli"), []byte("#!/bin/sh\necho --extension\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	h := &Host{App: a}
	adminReq := &peerRequest{host: h, policy: peerPolicy{level: p.AccessAdmin}}
	readOnlyAdmin := &peerRequest{host: h, policy: peerPolicy{level: p.AccessAdmin, readOnly: true}}

	// 1. Read-only admin cannot mutate browser CLI, token, or open stream.
	setBody := func(v any) *bytes.Reader {
		raw, _ := json.Marshal(v)
		return bytes.NewReader(raw)
	}
	for _, fn := range []func() error{
		func() error {
			req := httptest.NewRequest(http.MethodPut, "/peer/v1/automation/browser-cli", setBody(model.BrowserCLI{Enabled: true, Mode: "extension", AgentScope: "all"}))
			_, err := readOnlyAdmin.setBrowserCLI(httptest.NewRecorder(), req)
			return err
		},
		func() error {
			req := httptest.NewRequest(http.MethodPut, "/peer/v1/automation/browser-cli/token", setBody(map[string]string{"token": "tok"}))
			_, err := readOnlyAdmin.setBrowserToken(httptest.NewRecorder(), req)
			return err
		},
		func() error {
			req := httptest.NewRequest(http.MethodPost, "/peer/v1/browser/sessions/ensure", setBody(map[string]string{"sessionId": "s1"}))
			_, err := readOnlyAdmin.ensureBrowserSession(httptest.NewRecorder(), req)
			return err
		},
		func() error {
			req := httptest.NewRequest(http.MethodGet, "/peer/v1/browser/stream?sessionId=s1", nil)
			_, err := readOnlyAdmin.browserStream(httptest.NewRecorder(), req)
			return err
		},
	} {
		var ae *app.Error
		if err := fn(); !errors.As(err, &ae) || ae.Status != http.StatusForbidden {
			t.Fatalf("expected 403 for read-only admin, got %v", err)
		}
	}

	// 2. WebSocket browserStream must reject non-empty Origin header.
	originReq := httptest.NewRequest(http.MethodGet, "/peer/v1/browser/stream?sessionId=s1", nil)
	originReq.Header.Set("Origin", "https://evil.example")
	if _, err := adminReq.browserStream(httptest.NewRecorder(), originReq); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("expected permission error for browser Origin, got %v", err)
	}

	// 3. Writable admin can configure browser CLI & write-only token and read status.
	req := httptest.NewRequest(http.MethodPut, "/peer/v1/automation/browser-cli", setBody(model.BrowserCLI{
		Enabled: true, Mode: "extension", AgentScope: model.AgentScopeAll,
	}))
	if _, err := adminReq.setBrowserCLI(httptest.NewRecorder(), req); err != nil {
		t.Fatalf("setBrowserCLI: %v", err)
	}

	tokReq := httptest.NewRequest(http.MethodPut, "/peer/v1/automation/browser-cli/token", setBody(map[string]string{"token": "pw-secret-123"}))
	res, err := adminReq.setBrowserToken(httptest.NewRecorder(), tokReq)
	if err != nil {
		t.Fatalf("setBrowserToken: %v", err)
	}
	resJSON, _ := json.Marshal(res)
	if bytes.Contains(resJSON, []byte("pw-secret-123")) {
		t.Fatalf("token response leaked secret: %s", resJSON)
	}

	statusRes, err := adminReq.browserStatus(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/peer/v1/browser/status?sessionId=s1", nil))
	if err != nil {
		t.Fatalf("browserStatus: %v", err)
	}
	st, ok := statusRes.(model.BrowserLiveStatus)
	if !ok || !st.Enabled || !st.Ready || !st.HasToken || st.Mode != "extension" {
		t.Fatalf("unexpected browserStatus: %+v", statusRes)
	}
}
