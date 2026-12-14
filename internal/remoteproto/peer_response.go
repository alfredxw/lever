package remoteproto

import (
	"encoding/hex"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
)

// Documents are only accepted on file and preview routes. Isolated HTML preview
// routes (htmlPreview=true, served only under /p/{token}/) preserve web asset
// MIME types so ApplyIsolatedPreviewHeaders can set the isolated preview policy.
// Direct /api/* responses (htmlPreview=false) always enforce a non-executable
// sandbox CSP.
func copyPeerHeaders(dst, src http.Header, asset, htmlPreview bool) {
	kind, _, _ := mime.ParseMediaType(src.Get("Content-Type"))
	disposition, params, _ := mime.ParseMediaType(src.Get("Content-Disposition"))
	switch kind {
	case "application/json", "text/event-stream", "text/plain":
		dst.Set("Content-Type", kind+"; charset=utf-8")
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/avif", "image/bmp", "image/x-icon", "image/tiff",
		"audio/mpeg", "audio/wav", "audio/ogg", "audio/flac", "audio/aac", "audio/mp4", "audio/webm",
		"video/mp4", "video/quicktime", "video/webm", "video/ogg":
		dst.Set("Content-Type", kind)
	case "text/html":
		if asset {
			if htmlPreview {
				dst.Set("Content-Type", "text/html; charset=utf-8")
			} else {
				dst.Set("Content-Type", kind)
			}
		}
	case "image/svg+xml", "application/pdf":
		if asset {
			dst.Set("Content-Type", kind)
		}
	case "text/css", "text/javascript", "application/javascript", "application/manifest+json",
		"text/markdown", "application/xml", "text/xml", "text/csv", "text/yaml":
		if htmlPreview {
			dst.Set("Content-Type", kind+"; charset=utf-8")
		}
	case "application/wasm", "font/ttf", "font/otf", "font/woff", "font/woff2":
		if htmlPreview {
			dst.Set("Content-Type", kind)
		}
	case "application/zip":
		if src.Get("X-Lever-Kind") == "dir" {
			dst.Set("Content-Type", kind)
		}
	}
	if dst.Get("Content-Type") == "" || disposition == "attachment" {
		dst.Set("Content-Type", "application/octet-stream")
		name := params["filename"]
		if filepath.IsLocal(name) && filepath.Base(name) == name {
			dst.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		} else {
			dst.Set("Content-Disposition", "attachment")
		}
	}
	for _, key := range []string{"Content-Range", "Accept-Ranges"} {
		if value := src.Get(key); value != "" {
			dst.Set(key, value)
		}
	}
	if xk := src.Get("X-Lever-Kind"); xk == "file" || xk == "dir" {
		dst.Set("X-Lever-Kind", xk)
	}
	if xn := strings.TrimSpace(src.Get("X-Lever-Name")); xn != "" && filepath.IsLocal(xn) && filepath.Base(xn) == xn {
		dst.Set("X-Lever-Name", xn)
	}
	if xs := strings.ToLower(strings.TrimSpace(src.Get("X-Lever-Sha256"))); len(xs) == 64 {
		if _, err := hex.DecodeString(xs); err == nil {
			dst.Set("X-Lever-Sha256", xs)
		}
	}
	if !htmlPreview {
		dst.Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'")
	}
	dst.Set("Referrer-Policy", "no-referrer")
	dst.Set("X-Content-Type-Options", "nosniff")
	dst.Set("Cache-Control", "no-store")
}
