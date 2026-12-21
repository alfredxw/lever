package remoteproto

import (
	"errors"
	"net/http"
	"net/http/httputil"
	"strings"
)

// CopyPeerRequest forwards only application headers and, on the PTY route,
// the standard WebSocket handshake. Authentication is supplied by each hop.
func CopyPeerRequest(dst, src http.Header, path string) {
	for _, key := range []string{"Content-Type", "Last-Event-ID", "Range"} {
		if value := src.Get(key); value != "" {
			dst.Set(key, value)
		}
	}
	if isPeerHTMLPreviewPath(path) {
		for _, key := range []string{"Sec-Fetch-Dest", "Accept"} {
			if value := src.Get(key); value != "" {
				dst.Set(key, value)
			}
		}
	}
	isUpgrade := peerWebSocketRoute(path) && strings.EqualFold(src.Get("Upgrade"), "websocket")
	cleanPath := strings.TrimPrefix(strings.TrimPrefix(path, "/peer/v1/"), "/")
	if !isUpgrade && src.Get("Range") == "" && cleanPath != "events" && !strings.HasSuffix(cleanPath, "/events") && strings.Contains(strings.ToLower(src.Get("Accept-Encoding")), "gzip") {
		dst.Set("Accept-Encoding", "gzip")
	}
	if isUpgrade {
		dst.Set("Connection", "Upgrade")
		dst.Set("Upgrade", "websocket")
		dst.Set("Sec-WebSocket-Key", src.Get("Sec-WebSocket-Key"))
		dst.Set("Sec-WebSocket-Version", src.Get("Sec-WebSocket-Version"))
		if proto := src.Get("Sec-WebSocket-Protocol"); proto != "" {
			dst.Set("Sec-WebSocket-Protocol", proto)
		}
	}
}

func isPeerHTMLPreviewParts(parts []string) bool {
	return peerHTMLPreviewPrefixLen(parts) > 0
}

func isPeerHTMLPreviewPath(path string) bool {
	path = strings.TrimPrefix(path, "/peer/v1/")
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if isPeerHTMLPreviewParts(parts) {
		return true
	}
	return (len(parts) == 1 && (parts[0] == "host-file" || parts[0] == "visualizations")) ||
		(len(parts) == 3 && (((parts[0] == "runs" || parts[0] == "attachments") && parts[2] == "preview") || (parts[0] == "agents" && parts[2] == "file")))
}

func isSafeRelativeRedirect(loc string) bool {
	if loc == "" || len(loc) > 4096 || strings.HasPrefix(loc, "/") || strings.ContainsAny(loc, "\\:\r\n\x00") {
		return false
	}
	for _, seg := range strings.Split(loc, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

func IsAvatarImageID(id string) bool {
	if len(id) != 64 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func isImmutableAvatarRoute(parts []string) bool {
	return len(parts) == 2 && parts[0] == "avatars" && IsAvatarImageID(parts[1])
}

func peerWebSocketRoute(path string) bool {
	path = strings.TrimPrefix(path, "/peer/v1/")
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(parts) == 3 && parts[0] == "agents" && parts[1] != "" && parts[2] == "terminal" {
		return true
	}
	if len(parts) == 3 && parts[0] == "ports" && parts[1] != "" && parts[2] == "connect" {
		return true
	}
	if len(parts) == 2 && parts[0] == "remote-desktop" && (parts[1] == "system" || parts[1] == "stream") {
		return true
	}
	if len(parts) == 2 && parts[0] == "preview" && parts[1] == "connect" {
		return true
	}
	return false
}

type PeerRoundTrip func(*http.Request) (*http.Response, error)

func (f PeerRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type PeerProxyOptions struct {
	// OnHTMLPreviewRedirect rewrites a peer's relative HTML preview 302
	// redirect into an isolated /p/{token}/... preview URL.
	OnHTMLPreviewRedirect func(peerPrefix, escapedAsset string) (string, bool)
}

// ProxyPeer streams an Owner response, including SSE flushes and authorized
// bidirectional PTY upgrades. Neither browser cookies nor peer response headers
// are allowed to cross transports unchanged.
func ProxyPeer(w http.ResponseWriter, r *http.Request, route string, transport PeerRoundTrip) {
	ProxyPeerWithOptions(w, r, route, transport, PeerProxyOptions{})
}

func ProxyPeerWithOptions(w http.ResponseWriter, r *http.Request, route string, transport PeerRoundTrip, opts PeerProxyOptions) {
	upgrade := r.Header.Get("Upgrade")
	socket := r.Method == "GET" && peerWebSocketRoute(route) && strings.EqualFold(upgrade, "websocket")
	if upgrade != "" && !socket {
		http.Error(w, "unsupported upgrade", 400)
		return
	}
	if route == "" || strings.ContainsAny(route, "\\%") || strings.Contains(route, "..") || strings.HasPrefix(route, "/") {
		http.Error(w, "invalid node resource", 400)
		return
	}
	proxy := httputil.ReverseProxy{Transport: transport, FlushInterval: -1, Rewrite: func(pr *httputil.ProxyRequest) {
		out := pr.Out
		out.URL.Scheme = "http"
		out.URL.Host = "owner"
		out.Host = "owner"
		out.URL.Path = "/peer/v1/" + route
		out.URL.RawPath = ""
		out.URL.RawQuery = r.URL.RawQuery
		out.Header = make(http.Header)
		CopyPeerRequest(out.Header, r.Header, route)
	}, ModifyResponse: func(resp *http.Response) error {
		safe := make(http.Header)
		if resp.StatusCode == http.StatusSwitchingProtocols {
			if !socket || !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") {
				return errors.New("invalid Owner protocol upgrade")
			}
			safe.Set("Connection", "Upgrade")
			safe.Set("Upgrade", "websocket")
			safe.Set("Sec-WebSocket-Accept", resp.Header.Get("Sec-WebSocket-Accept"))
			if proto := resp.Header.Get("Sec-WebSocket-Protocol"); proto != "" {
				safe.Set("Sec-WebSocket-Protocol", proto)
			}
		} else {
			parts := strings.Split(route, "/")
			htmlPreviewStatic := isPeerHTMLPreviewParts(parts)
			isVisualizationEntry := len(parts) == 1 && parts[0] == "visualizations"
			asset := htmlPreviewStatic ||
				isVisualizationEntry ||
				(len(parts) == 1 && parts[0] == "host-file") ||
				(len(parts) == 3 && (((parts[0] == "runs" || parts[0] == "attachments") && parts[2] == "preview") || (parts[0] == "agents" && parts[2] == "file")))
			htmlPreviewEntry := asset && r.Method == http.MethodGet &&
				r.URL.Query().Get("download") != "true" &&
				r.URL.Query().Get("raw") != "true" &&
				r.URL.Query().Get("info") != "true" &&
				(isVisualizationEntry ||
					r.URL.Query().Get("preview") == "html" ||
					r.URL.Query().Get("kind") == "html" ||
					r.URL.Query().Get("kind") == "visualization" ||
					r.URL.Query().Get("kind") == "asset")
			if htmlPreviewEntry && resp.StatusCode == http.StatusFound {
				if loc := resp.Header.Get("Location"); isSafeRelativeRedirect(loc) {
					target := loc
					if opts.OnHTMLPreviewRedirect != nil {
						peerPrefix, escapedAsset, ok := ParsePeerPreviewRedirect(route, loc)
						if !ok {
							return errors.New("invalid preview redirect")
						}
						rewritten, ok := opts.OnHTMLPreviewRedirect(peerPrefix, escapedAsset)
						if !ok {
							return errors.New("preview redirect unavailable")
						}
						target = rewritten
					}
					safe.Set("Location", target)
					safe.Set("Cache-Control", "no-store")
				} else {
					return errors.New("invalid preview redirect")
				}
			} else {
				// Non-isolated /api/* responses never execute untrusted HTML on
				// the host origin; browser-executable previews only load from
				// isolated /p/{token}/ routes via ServeIsolatedPeerPreview.
				copyPeerHeaders(safe, resp.Header, asset, false)
				if resp.Header.Get(HeaderDropboxQueued) == "1" {
					safe.Set(HeaderDropboxQueued, "1")
				}
				if strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip") &&
					strings.EqualFold(strings.TrimSpace(resp.Header.Get("Content-Encoding")), "gzip") {
					safe.Set("Content-Encoding", "gzip")
					safe.Set("Vary", "Accept-Encoding")
				}
				if resp.StatusCode == http.StatusOK && isImmutableAvatarRoute(parts) {
					safe.Set("Cache-Control", "private, max-age=31536000, immutable")
				}
			}
			// ReverseProxy appends headers. Replace the outer application's page
			// policy with the gateway's headers before copying them.
			for key := range safe {
				w.Header().Del(key)
			}
		}
		resp.Header = safe
		resp.Trailer = nil
		return nil
	}, ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
		var he *HTTPError
		if errors.As(err, &he) {
			http.Error(w, he.Message, he.Status)
			return
		}
		http.Error(w, "connection to target device interrupted", 502)
	}}
	proxy.ServeHTTP(w, r)
}
