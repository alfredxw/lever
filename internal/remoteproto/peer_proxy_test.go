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

func TestProxyPeerHTMLPreviewRedirectAndWebAssets(t *testing.T) {
	// Relative 302 redirect on HTML preview clears outer Hub CSP and preserves Location.
	req := httptest.NewRequest(http.MethodGet, "/api/nodes/n1/runs/r1/preview?kind=html&path=prototypes/larkx/index.html", nil)
	req.Header.Set("Sec-Fetch-Dest", "iframe")
	w := httptest.NewRecorder()
	w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
	ProxyPeer(w, req, "runs/r1/preview", func(out *http.Request) (*http.Response, error) {
		if out.Header.Get("Sec-Fetch-Dest") != "iframe" {
			t.Fatalf("expected Sec-Fetch-Dest forwarded, got %q", out.Header.Get("Sec-Fetch-Dest"))
		}
		h := http.Header{}
		h.Set("Location", "preview/fs/w0/prototypes/larkx/index.html")
		return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	if w.Code != http.StatusFound || w.Header().Get("Location") != "preview/fs/w0/prototypes/larkx/index.html" || w.Header().Get("Content-Security-Policy") != "" {
		t.Fatalf("unexpected preview redirect: %d headers=%v", w.Code, w.Header())
	}

	// Static CSS/JS assets under preview/fs/ and visualizations/fs/ preserve web MIME types with no restrictive CSP.
	for _, tc := range []struct {
		route, ct, wantCT string
	}{
		{"runs/r1/preview/fs/w0/prototypes/larkx/shared.css", "text/css; charset=utf-8", "text/css; charset=utf-8"},
		{"runs/r1/preview/fs/w0/prototypes/larkx/shared.js", "text/javascript; charset=utf-8", "text/javascript; charset=utf-8"},
		{"runs/r1/preview/fs/w0/prototypes/larkx/index.html", "text/html; charset=utf-8", "text/html; charset=utf-8"},
		{"visualizations/fs/scope1/chart.html", "text/html; charset=utf-8", "text/html; charset=utf-8"},
		{"visualizations/fs/scope1/chart.css", "text/css; charset=utf-8", "text/css; charset=utf-8"},
	} {
		assetReq := httptest.NewRequest(http.MethodGet, "/api/nodes/n1/"+tc.route, nil)
		assetW := httptest.NewRecorder()
		assetW.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		ProxyPeer(assetW, assetReq, tc.route, func(_ *http.Request) (*http.Response, error) {
			h := http.Header{}
			h.Set("Content-Type", tc.ct)
			return &http.Response{StatusCode: http.StatusOK, Header: h, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		})
		if assetW.Code != http.StatusOK || assetW.Header().Get("Content-Type") != tc.wantCT || assetW.Header().Get("Content-Security-Policy") != "" {
			t.Fatalf("%s: status=%d headers=%v", tc.route, assetW.Code, assetW.Header())
		}
	}

	// Standalone /visualizations redirect clears Hub CSP and forwards Accept/Sec-Fetch-Dest.
	vizReq := httptest.NewRequest(http.MethodGet, "/api/nodes/n1/visualizations?path=%2Ftmp%2Fchart.html", nil)
	vizReq.Header.Set("Accept", "text/html")
	vizW := httptest.NewRecorder()
	vizW.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
	ProxyPeer(vizW, vizReq, "visualizations", func(out *http.Request) (*http.Response, error) {
		if out.Header.Get("Accept") != "text/html" {
			t.Fatalf("expected Accept forwarded on visualizations, got %q", out.Header.Get("Accept"))
		}
		h := http.Header{}
		h.Set("Location", "visualizations/fs/scope1/chart.html")
		return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	if vizW.Code != http.StatusFound || vizW.Header().Get("Location") != "visualizations/fs/scope1/chart.html" || vizW.Header().Get("Content-Security-Policy") != "" {
		t.Fatalf("unexpected visualizations redirect: %d headers=%v", vizW.Code, vizW.Header())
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
