package remoteproto

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPeerWebSocketRoutesAndHeaderForwarding(t *testing.T) {
	allowed := []string{
		"agents/ag-1/terminal",
		"/peer/v1/agents/ag-1/terminal",
		"ports/3000/connect",
		"/peer/v1/ports/5173/connect",
		"preview/connect",
		"/peer/v1/preview/connect",
		"remote-desktop/stream",
		"/peer/v1/remote-desktop/system",
	}
	for _, p := range allowed {
		if !peerWebSocketRoute(p) {
			t.Errorf("expected peerWebSocketRoute(%q) = true", p)
		}
	}

	blocked := []string{
		"overview",
		"ports/3000",
		"ports//connect",
		"preview/other",
		"transfer/read",
		"remote-desktop/ice",
		"remote-desktop/shell",
		"remote-desktop/stream/other",
	}
	for _, p := range blocked {
		if peerWebSocketRoute(p) {
			t.Errorf("expected peerWebSocketRoute(%q) = false", p)
		}
	}

	src := http.Header{}
	src.Set("Upgrade", "websocket")
	src.Set("Connection", "Upgrade")
	src.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	src.Set("Sec-WebSocket-Version", "13")
	src.Set("Sec-WebSocket-Protocol", "binary")
	src.Set("Cookie", "session=secret")

	dst := http.Header{}
	CopyPeerRequest(dst, src, "ports/3000/connect")
	if dst.Get("Upgrade") != "websocket" || dst.Get("Sec-WebSocket-Key") == "" || dst.Get("Sec-WebSocket-Protocol") != "binary" {
		t.Fatalf("expected websocket upgrade headers forwarded on ports/3000/connect, got %v", dst)
	}
	if dst.Get("Cookie") != "" {
		t.Fatalf("expected Cookie stripped across peer boundary, got %q", dst.Get("Cookie"))
	}
}

func TestCopyPeerHeadersPreservesValidatedTransferMetadata(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	src := http.Header{}
	src.Set("Content-Type", "application/zip")
	src.Set("X-Lever-Kind", "dir")
	src.Set("X-Lever-Name", "bundle")
	src.Set("X-Lever-Sha256", sum)

	dst := http.Header{}
	copyPeerHeaders(dst, src, false, false)
	if dst.Get("Content-Type") != "application/zip" {
		t.Fatalf("Content-Type = %q, want application/zip", dst.Get("Content-Type"))
	}
	if dst.Get("X-Lever-Kind") != "dir" || dst.Get("X-Lever-Name") != "bundle" || dst.Get("X-Lever-Sha256") != sum {
		t.Fatalf("transfer headers lost: %v", dst)
	}

	// Malformed or path-traversing metadata must be dropped.
	badSrc := http.Header{}
	badSrc.Set("X-Lever-Kind", "symlink")
	badSrc.Set("X-Lever-Name", "../evil")
	badSrc.Set("X-Lever-Sha256", "not-hex")
	badDst := http.Header{}
	copyPeerHeaders(badDst, badSrc, false, false)
	if badDst.Get("X-Lever-Kind") != "" || badDst.Get("X-Lever-Name") != "" || badDst.Get("X-Lever-Sha256") != "" {
		t.Fatalf("expected invalid transfer metadata stripped, got %v", badDst)
	}
}

func TestProxyPeerHostFileAssetHeaders(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/nodes/n1/host-file?path=%2Ftmp%2Fdemo.html&raw=true", nil)
	w := httptest.NewRecorder()
	ProxyPeer(w, req, "host-file", func(out *http.Request) (*http.Response, error) {
		if out.URL.Path != "/peer/v1/host-file" {
			t.Fatalf("forwarded path = %q, want /peer/v1/host-file", out.URL.Path)
		}
		h := http.Header{}
		h.Set("Content-Type", "text/html")
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     h,
			Body:       io.NopCloser(strings.NewReader("<h1>ok</h1>")),
		}, nil
	})
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/html" {
		t.Fatalf("unexpected proxied host-file response: %d headers=%v", w.Code, w.Header())
	}
}

func TestProxyPeerHTMLPreviewIsolationAndRewrite(t *testing.T) {
	// 1. Entry redirect rewrites into isolated /p/{token}/ URL via OnHTMLPreviewRedirect.
	req := httptest.NewRequest(http.MethodGet, "/api/nodes/n1/runs/r1/preview?kind=html&path=prototypes/larkx/index.html", nil)
	req.Header.Set("Sec-Fetch-Dest", "iframe")
	w := httptest.NewRecorder()
	var gotPrefix, gotAsset string
	ProxyPeerWithOptions(w, req, "runs/r1/preview", func(out *http.Request) (*http.Response, error) {
		if out.Header.Get("Sec-Fetch-Dest") != "iframe" {
			t.Fatalf("expected Sec-Fetch-Dest forwarded, got %q", out.Header.Get("Sec-Fetch-Dest"))
		}
		h := http.Header{}
		h.Set("Location", "preview/fs/w0/prototypes/larkx/index.html")
		return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
	}, PeerProxyOptions{
		OnHTMLPreviewRedirect: func(peerPrefix, escapedAsset string) (string, bool) {
			gotPrefix, gotAsset = peerPrefix, escapedAsset
			return "http://127.0.0.1:49999/p/tok1/" + escapedAsset, true
		},
	})
	if w.Code != http.StatusFound || w.Header().Get("Location") != "http://127.0.0.1:49999/p/tok1/prototypes/larkx/index.html" {
		t.Fatalf("unexpected rewritten preview redirect: %d headers=%v", w.Code, w.Header())
	}
	if gotPrefix != "runs/r1/preview/fs/w0/" || gotAsset != "prototypes/larkx/index.html" {
		t.Fatalf("parsed redirect = (%q, %q)", gotPrefix, gotAsset)
	}

	// 2. Direct /api/* static preview hits MUST NOT execute untrusted HTML on the host origin.
	directReq := httptest.NewRequest(http.MethodGet, "/api/nodes/n1/runs/r1/preview/fs/w0/index.html", nil)
	directW := httptest.NewRecorder()
	ProxyPeer(directW, directReq, "runs/r1/preview/fs/w0/index.html", func(_ *http.Request) (*http.Response, error) {
		h := http.Header{}
		h.Set("Content-Type", "text/html; charset=utf-8")
		return &http.Response{StatusCode: http.StatusOK, Header: h, Body: io.NopCloser(strings.NewReader("<script>alert(1)</script>"))}, nil
	})
	if !strings.Contains(directW.Header().Get("Content-Security-Policy"), "sandbox; default-src 'none'") {
		t.Fatalf("expected non-executable CSP on direct /api/ preview, got %q", directW.Header().Get("Content-Security-Policy"))
	}

	// 3. Standalone /visualizations redirect parses into visualizations/fs/{scope}/.
	vizReq := httptest.NewRequest(http.MethodGet, "/api/nodes/n1/visualizations?path=%2Ftmp%2Fchart.html", nil)
	vizReq.Header.Set("Accept", "text/html")
	vizW := httptest.NewRecorder()
	ProxyPeerWithOptions(vizW, vizReq, "visualizations", func(out *http.Request) (*http.Response, error) {
		if out.Header.Get("Accept") != "text/html" {
			t.Fatalf("expected Accept forwarded on visualizations, got %q", out.Header.Get("Accept"))
		}
		h := http.Header{}
		h.Set("Location", "visualizations/fs/scope1/chart.html")
		return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
	}, PeerProxyOptions{
		OnHTMLPreviewRedirect: func(peerPrefix, escapedAsset string) (string, bool) {
			if peerPrefix != "visualizations/fs/scope1/" || escapedAsset != "chart.html" {
				t.Fatalf("unexpected viz parsed redirect: (%q, %q)", peerPrefix, escapedAsset)
			}
			return "/p/tok2/" + escapedAsset, true
		},
	})
	if vizW.Code != http.StatusFound || vizW.Header().Get("Location") != "/p/tok2/chart.html" {
		t.Fatalf("unexpected visualizations redirect: %d headers=%v", vizW.Code, vizW.Header())
	}

	// 4. ServeIsolatedPeerPreview preserves web MIME types, injects runtime into HTML, and applies CSP per mode.
	for _, tc := range []struct {
		name           string
		isolatedOrigin bool
		ancestors      string
		wantCSP        string
		wantACAO       string
	}{
		{
			name:           "isolated origin allows full web capabilities",
			isolatedOrigin: true,
			ancestors:      "http://127.0.0.1:41234",
			wantCSP:        "frame-ancestors 'self' http://127.0.0.1:41234",
			wantACAO:       "",
		},
		{
			name:           "single-domain fallback enforces sandbox CSP and CORS",
			isolatedOrigin: false,
			wantCSP:        IsolatedPreviewSandboxCSP,
			wantACAO:       "*",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			htmlReq := httptest.NewRequest(http.MethodGet, "/p/tok1/prototypes/index.html", nil)
			htmlW := httptest.NewRecorder()
			ServeIsolatedPeerPreview(htmlW, htmlReq, "runs/r1/preview/fs/w0/prototypes/index.html", IsolatedPreviewConfig{
				IsolatedOrigin: tc.isolatedOrigin,
				FrameAncestors: tc.ancestors,
			}, func(_ *http.Request) (*http.Response, error) {
				h := http.Header{}
				h.Set("Content-Type", "text/html; charset=utf-8")
				return &http.Response{StatusCode: http.StatusOK, Header: h, Body: io.NopCloser(strings.NewReader("<!doctype html><html><head><title>Demo</title></head><body>Hi</body></html>"))}, nil
			})
			if htmlW.Code != http.StatusOK || htmlW.Header().Get("Content-Type") != "text/html; charset=utf-8" ||
				htmlW.Header().Get("Content-Security-Policy") != tc.wantCSP ||
				htmlW.Header().Get("Access-Control-Allow-Origin") != tc.wantACAO {
				t.Fatalf("unexpected isolated HTML headers: status=%d headers=%v", htmlW.Code, htmlW.Header())
			}
			body := htmlW.Body.String()
			if !strings.HasPrefix(body, "<!doctype html><html><head><script>") || !strings.Contains(body, "lever:preview-location") || !strings.Contains(body, "localStorage") {
				t.Fatalf("expected runtime script injected after <head> preserving doctype, got %q", body)
			}

			cssReq := httptest.NewRequest(http.MethodGet, "/p/tok1/prototypes/shared.css", nil)
			cssW := httptest.NewRecorder()
			ServeIsolatedPeerPreview(cssW, cssReq, "runs/r1/preview/fs/w0/prototypes/shared.css", IsolatedPreviewConfig{
				IsolatedOrigin: tc.isolatedOrigin,
				FrameAncestors: tc.ancestors,
			}, func(_ *http.Request) (*http.Response, error) {
				h := http.Header{}
				h.Set("Content-Type", "text/css; charset=utf-8")
				return &http.Response{StatusCode: http.StatusOK, Header: h, Body: io.NopCloser(strings.NewReader("body{color:#222}"))}, nil
			})
			if cssW.Code != http.StatusOK || cssW.Header().Get("Content-Type") != "text/css; charset=utf-8" || cssW.Body.String() != "body{color:#222}" {
				t.Fatalf("unexpected isolated CSS response: status=%d headers=%v body=%q", cssW.Code, cssW.Header(), cssW.Body.String())
			}
		})
	}
}

func TestProxyPeerGzipPassthrough(t *testing.T) {
	// Gzip-capable caller on normal JSON route gets end-to-end gzip preserved.
	req := httptest.NewRequest(http.MethodGet, "/api/nodes/n1/overview", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	w := httptest.NewRecorder()
	ProxyPeer(w, req, "overview", func(out *http.Request) (*http.Response, error) {
		if out.Header.Get("Accept-Encoding") != "gzip" {
			t.Fatalf("expected Accept-Encoding=gzip forwarded, got %q", out.Header.Get("Accept-Encoding"))
		}
		h := http.Header{}
		h.Set("Content-Type", "application/json")
		h.Set("Content-Encoding", "gzip")
		h.Set("Vary", "Accept-Encoding")
		return &http.Response{StatusCode: http.StatusOK, Header: h, Body: io.NopCloser(strings.NewReader("fake-gzip-bytes"))}, nil
	})
	if w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("expected gzip headers preserved, got %v", w.Header())
	}

	// SSE /events and Range requests must not forward Accept-Encoding: gzip.
	dst := http.Header{}
	src := http.Header{}
	src.Set("Accept-Encoding", "gzip")
	CopyPeerRequest(dst, src, "events")
	if dst.Get("Accept-Encoding") != "" {
		t.Fatalf("events must not forward Accept-Encoding, got %q", dst.Get("Accept-Encoding"))
	}
	src.Set("Range", "bytes=0-100")
	CopyPeerRequest(dst, src, "attachments/a1")
	if dst.Get("Accept-Encoding") != "" {
		t.Fatalf("Range request must not forward Accept-Encoding, got %q", dst.Get("Accept-Encoding"))
	}
}
