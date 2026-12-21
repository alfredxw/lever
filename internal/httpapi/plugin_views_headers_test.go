package httpapi

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetPluginViewHeadersSandboxesActiveDocumentsOutsideIframe(t *testing.T) {
	activeTypes := []string{
		"text/html; charset=utf-8",
		"image/svg+xml",
		"application/xhtml+xml",
		"application/xml; charset=utf-8",
		"text/xml",
	}
	for _, mediaType := range activeTypes {
		for _, dest := range []string{"document", "object", "embed"} {
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9999/v/tok/doc", nil)
			req.Header.Set("Sec-Fetch-Dest", dest)
			rec := httptest.NewRecorder()
			setPluginViewHeaders(rec, req, mediaType, "http://127.0.0.1:4193", []string{"https://api.example.com"})
			csp := rec.Header().Get("Content-Security-Policy")
			if !strings.HasPrefix(csp, "sandbox; default-src 'none'; frame-ancestors http://127.0.0.1:4193") {
				t.Fatalf("mediaType=%q dest=%q: expected strict sandbox CSP, got %q", mediaType, dest, csp)
			}
		}

		// Inside iframe, normal plugin view CSP applies.
		iframeReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9999/v/tok/doc", nil)
		iframeReq.Header.Set("Sec-Fetch-Dest", "iframe")
		iframeRec := httptest.NewRecorder()
		setPluginViewHeaders(iframeRec, iframeReq, mediaType, "http://127.0.0.1:4193", []string{"https://api.example.com"})
		iframeCSP := iframeRec.Header().Get("Content-Security-Policy")
		if strings.HasPrefix(iframeCSP, "sandbox;") || !strings.Contains(iframeCSP, "connect-src 'self' https://api.example.com") {
			t.Fatalf("mediaType=%q dest=iframe: unexpected CSP %q", mediaType, iframeCSP)
		}
	}

	// SVG rendered via <img> stays sandboxed while allowing inline <style> and embedded data: rasters.
	svgImgReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9999/v/tok/icon.svg", nil)
	svgImgReq.Header.Set("Sec-Fetch-Dest", "image")
	svgImgRec := httptest.NewRecorder()
	setPluginViewHeaders(svgImgRec, svgImgReq, "image/svg+xml", "http://127.0.0.1:4193", nil)
	svgImgCSP := svgImgRec.Header().Get("Content-Security-Policy")
	if !strings.HasPrefix(svgImgCSP, "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; frame-ancestors http://127.0.0.1:4193") {
		t.Fatalf("svg image CSP = %q", svgImgCSP)
	}
}

func TestParsePortTunnelRoute(t *testing.T) {
	valid := []struct {
		route string
		port  string
	}{
		{"ports/1/connect", "1"},
		{"ports/22/connect", "22"},
		{"ports/8080/connect", "8080"},
		{"ports/65535/connect", "65535"},
	}
	for _, tc := range valid {
		got, ok := parsePortTunnelRoute(tc.route)
		if !ok || got != tc.port {
			t.Fatalf("parsePortTunnelRoute(%q) = (%q, %v), want (%q, true)", tc.route, got, ok, tc.port)
		}
	}
	invalid := []string{
		"",
		"overview",
		"events",
		"host-file",
		"agents/a1/terminal",
		"remote-desktop/shell",
		"transfer/read",
		"ports/0/connect",
		"ports/65536/connect",
		"ports/-1/connect",
		"ports/+80/connect",
		"ports/080/connect",
		"ports/80/probe",
		"ports/80/connect/extra",
		"ports/80/../overview/connect",
		"ports/abc/connect",
	}
	for _, route := range invalid {
		if got, ok := parsePortTunnelRoute(route); ok {
			t.Fatalf("parsePortTunnelRoute(%q) = (%q, true), want false", route, got)
		}
	}
}

func TestIsReadOnlyRemoteActionExcludesSSHTest(t *testing.T) {
	if isReadOnlyRemoteAction("ssh_test") {
		t.Fatal("ssh_test must not be classified as a read-only remote action")
	}
	if !isReadOnlyRemoteAction("status") || !isReadOnlyRemoteAction("cloud_providers") {
		t.Fatal("expected status and cloud_providers to remain in base read-only action set")
	}
}

func TestIsBroadHostPreviewDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	if !isBroadHostPreviewDir(home) {
		t.Fatalf("expected $HOME %q to be treated as a broad host preview dir", home)
	}
	if resolved, err := filepath.EvalSymlinks(home); err == nil && !isBroadHostPreviewDir(resolved) {
		t.Fatalf("expected symlink-resolved $HOME %q to be treated as a broad host preview dir", resolved)
	}
	root := filepath.VolumeName(home) + string(filepath.Separator)
	if !isBroadHostPreviewDir(root) {
		t.Fatalf("expected filesystem root %q to be treated as a broad host preview dir", root)
	}
	sub := filepath.Join(home, "projects", "demo")
	if isBroadHostPreviewDir(sub) {
		t.Fatalf("expected normal subdirectory %q not to be treated as broad host preview dir", sub)
	}
}
