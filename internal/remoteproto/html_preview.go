package remoteproto

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"strings"
)

const (
	// IsolatedPreviewSandboxCSP forces an opaque origin on single-domain Hub
	// deployments while preserving interactive scripts, forms, popups, modals,
	// downloads, and external CDNs/fetches.
	IsolatedPreviewSandboxCSP = "sandbox allow-scripts allow-forms allow-popups allow-downloads allow-modals allow-popups-to-escape-sandbox"

	maxPreviewRuntimeInjectBytes = 16 << 20
)

// previewRuntimeScript is injected into isolated HTML previews so:
//  1. Prototypes accessing localStorage/sessionStorage inside a single-domain
//     opaque sandbox gracefully fall back to in-memory Storage instead of
//     crashing with SecurityError (real isolated origins keep native Storage).
//  2. Multi-page prototypes report in-frame navigations and _blank links back to
//     the parent Lever shell via postMessage without requiring same-origin DOM
//     access.
const previewRuntimeScript = `<script>(function(){` +
	`function s(n){try{void window[n];return;}catch(_){}var d=Object.create(null);` +
	`var o={get length(){return Object.keys(d).length;},` +
	`key:function(i){var k=Object.keys(d);return i>=0&&i<k.length?k[i]:null;},` +
	`getItem:function(k){k=String(k);return Object.prototype.hasOwnProperty.call(d,k)?d[k]:null;},` +
	`setItem:function(k,v){d[String(k)]=String(v);},` +
	`removeItem:function(k){delete d[String(k)];},` +
	`clear:function(){d=Object.create(null);}};` +
	`try{Object.defineProperty(window,n,{value:o,configurable:true});}catch(_){}}` +
	`s("localStorage");s("sessionStorage");` +
	`if(window.parent===window)return;` +
	`var isRoot=window.parent===window.top;` +
	`var m=/^(\/p\/[^/]+\/)(.*)$/.exec(location.pathname);if(!m)return;` +
	`var p=m[1],base="";try{base=new URL(location.href).origin;}catch(_){return;}` +
	`function parse(h){try{var u=new URL(h,location.href);` +
	`if(u.origin!==base||u.pathname.indexOf(p)!==0)return null;` +
	`return{path:u.pathname.slice(p.length),hash:u.hash||""};}catch(_){return null;}}` +
	`function isHtml(n){return !!(n&&(n.path===""||n.path.charAt(n.path.length-1)==="/"||/\.html?$/i.test(n.path)));}` +
	`function report(){if(!isRoot)return;var c=parse(location.href);if(!c)return;` +
	`try{window.parent.postMessage({type:"lever:preview-location",prefix:p,path:c.path,hash:c.hash},"*");}catch(_){}}` +
	`if(document.readyState==="loading"){document.addEventListener("DOMContentLoaded",report,{once:true});}else{report();}` +
	`window.addEventListener("hashchange",report);` +
	`document.addEventListener("click",function(e){` +
	`if(e.defaultPrevented||e.button!==0||e.metaKey||e.ctrlKey||e.shiftKey||e.altKey)return;` +
	`var t=e.target;if(!t||typeof t.closest!=="function")return;` +
	`var a=t.closest("a[href]");if(!a||a.hasAttribute("download"))return;` +
	`var rh=(a.getAttribute("href")||"").trim();if(!rh||rh.charAt(0)==="#")return;` +
	`var ta=(a.getAttribute("target")||"").trim().toLowerCase();` +
	`if(!isRoot){if(ta==="_top"||ta==="_parent"){e.preventDefault();location.href=a.href;}return;}` +
	`var nxt=parse(a.href);` +
	`if(ta==="_blank"){` +
	`if(isHtml(nxt)){e.preventDefault();` +
	`try{window.parent.postMessage({type:"lever:preview-navigate",prefix:p,path:nxt.path,hash:nxt.hash,newTab:true},"*");}catch(_){}}` +
	`return;}` +
	`if(!ta||ta==="_self"||ta==="_parent"||ta==="_top"){` +
	`if(isHtml(nxt)){e.preventDefault();` +
	`try{window.parent.postMessage({type:"lever:preview-navigate",prefix:p,path:nxt.path,hash:nxt.hash,newTab:false},"*");}catch(_){}` +
	`return;}` +
	`if(ta==="_top"||ta==="_parent"){e.preventDefault();location.href=a.href;}}` +
	`});` +
	`})();</script>`

// IsolatedPreviewConfig configures headers for an isolated /p/{token}/ preview.
type IsolatedPreviewConfig struct {
	// IsolatedOrigin is true when served on a dedicated origin (separate local
	// loopback port or dedicated preview domain). When false (single-domain
	// Hub fallback), CSP sandbox enforces an opaque null origin and CORS allows
	// relative module/fetch requests from that opaque origin.
	IsolatedOrigin bool
	// FrameAncestors lists allowed embedding origins when IsolatedOrigin is true.
	FrameAncestors string
}

// ApplyIsolatedPreviewHeaders writes security and compatibility headers for
// isolated HTML preview responses.
func ApplyIsolatedPreviewHeaders(h http.Header, cfg IsolatedPreviewConfig) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	if cfg.IsolatedOrigin {
		if ancestors := strings.TrimSpace(cfg.FrameAncestors); ancestors != "" {
			h.Set("Content-Security-Policy", "frame-ancestors 'self' "+ancestors)
		} else {
			h.Del("Content-Security-Policy")
		}
		h.Del("Access-Control-Allow-Origin")
		return
	}
	h.Set("Content-Security-Policy", IsolatedPreviewSandboxCSP)
	h.Set("Access-Control-Allow-Origin", "*")
}

// InjectHTMLPreviewRuntime inserts the preview runtime script right after
// <head>, <!doctype ...>, or <html> (skipping HTML comments) so Standards Mode
// is preserved and the storage shim runs before document scripts.
func InjectHTMLPreviewRuntime(data []byte) []byte {
	if len(data) == 0 {
		return []byte(previewRuntimeScript)
	}
	pos := findHTMLRuntimeInsertOffset(data)
	out := make([]byte, 0, len(data)+len(previewRuntimeScript))
	out = append(out, data[:pos]...)
	out = append(out, previewRuntimeScript...)
	out = append(out, data[pos:]...)
	return out
}

func findHTMLRuntimeInsertOffset(data []byte) int {
	limit := len(data)
	if limit > 8192 {
		limit = 8192
	}
	head := data[:limit]
	doctypeEnd := -1
	htmlEnd := -1

	for i := 0; i < len(head); i++ {
		if head[i] != '<' {
			continue
		}
		if bytes.HasPrefix(head[i:], []byte("<!--")) {
			end := bytes.Index(head[i+4:], []byte("-->"))
			if end < 0 {
				break
			}
			i += 4 + end + 2
			continue
		}
		if hasTagFold(head[i:], "<head") {
			if closeIdx := bytes.IndexByte(head[i:], '>'); closeIdx >= 0 {
				return i + closeIdx + 1
			}
		}
		if doctypeEnd < 0 && hasTagFold(head[i:], "<!doctype") {
			if closeIdx := bytes.IndexByte(head[i:], '>'); closeIdx >= 0 {
				doctypeEnd = i + closeIdx + 1
			}
		}
		if htmlEnd < 0 && hasTagFold(head[i:], "<html") {
			if closeIdx := bytes.IndexByte(head[i:], '>'); closeIdx >= 0 {
				htmlEnd = i + closeIdx + 1
			}
		}
	}
	if htmlEnd >= 0 {
		return htmlEnd
	}
	if doctypeEnd >= 0 {
		return doctypeEnd
	}
	return 0
}

func hasTagFold(b []byte, tag string) bool {
	if len(b) < len(tag) {
		return false
	}
	if !strings.EqualFold(string(b[:len(tag)]), tag) {
		return false
	}
	if len(b) == len(tag) {
		return true
	}
	next := b[len(tag)]
	return next == '>' || next == '/' || next == ' ' || next == '\t' || next == '\r' || next == '\n'
}

// ParsePeerPreviewRedirect resolves a relative 302 Location returned by a peer
// preview entry route (such as runs/{id}/preview -> preview/fs/w0/a/b.html)
// into a static peer prefix and escaped asset path for isolated /p/{token}/
// serving.
func ParsePeerPreviewRedirect(entryRoute, location string) (peerPrefix, escapedAsset string, ok bool) {
	if !isSafeRelativeRedirect(location) {
		return "", "", false
	}
	cleanEntry := strings.TrimPrefix(strings.TrimPrefix(entryRoute, "/peer/v1/"), "/")
	if cleanEntry == "" || strings.ContainsAny(cleanEntry, "\\\r\n\x00") || strings.Contains(cleanEntry, "..") {
		return "", "", false
	}
	base := ""
	if idx := strings.LastIndex(cleanEntry, "/"); idx >= 0 {
		base = cleanEntry[:idx+1]
	}
	full := base + location
	parts := strings.Split(full, "/")
	prefixLen := peerHTMLPreviewPrefixLen(parts)
	if prefixLen == 0 || len(parts) <= prefixLen {
		return "", "", false
	}
	for _, seg := range parts[:prefixLen] {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "%\\") {
			return "", "", false
		}
	}
	peerPrefix = strings.Join(parts[:prefixLen], "/") + "/"
	escapedAsset = strings.Join(parts[prefixLen:], "/")
	if escapedAsset == "" {
		return "", "", false
	}
	return peerPrefix, escapedAsset, true
}

func peerHTMLPreviewPrefixLen(parts []string) int {
	if len(parts) >= 2 && parts[0] == "host-file-preview" {
		return 2
	}
	if len(parts) >= 3 && parts[0] == "visualizations" && parts[1] == "fs" {
		return 3
	}
	if len(parts) >= 4 && (parts[0] == "agents" || parts[0] == "skills") && parts[2] == "file-preview" {
		return 4
	}
	if len(parts) >= 4 && parts[0] == "attachments" && parts[2] == "preview" && parts[3] == "fs" {
		return 4
	}
	if len(parts) >= 5 && parts[0] == "runs" && parts[2] == "preview" && (parts[3] == "fs" || parts[3] == "viz") {
		return 5
	}
	if len(parts) >= 6 && parts[0] == "shared-conversations" && parts[3] == "preview" && (parts[4] == "fs" || parts[4] == "viz") {
		return 6
	}
	return 0
}

// ServeIsolatedPeerPreview proxies a static preview asset under /p/{token}/ to
// a remote peer's /peer/v1/<route> endpoint, enforcing isolated preview headers
// and injecting the preview runtime script into HTML documents.
func ServeIsolatedPeerPreview(w http.ResponseWriter, r *http.Request, route string, cfg IsolatedPreviewConfig, transport PeerRoundTrip) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if route == "" || strings.ContainsAny(route, "\\\x00") || strings.Contains(route, "..") || strings.HasPrefix(route, "/") {
		http.Error(w, "invalid preview asset", http.StatusBadRequest)
		return
	}
	parts := strings.Split(route, "/")
	if !isPeerHTMLPreviewParts(parts) {
		http.Error(w, "invalid preview route", http.StatusBadRequest)
		return
	}
	proxy := httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			out := pr.Out
			out.URL.Scheme = "http"
			out.URL.Host = "owner"
			out.Host = "owner"
			out.URL.Path = "/peer/v1/" + route
			out.URL.RawPath = ""
			out.URL.RawQuery = ""
			out.Header = make(http.Header)
			for _, key := range []string{"Range", "Sec-Fetch-Dest", "Accept"} {
				if value := r.Header.Get(key); value != "" {
					out.Header.Set(key, value)
				}
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			safe := make(http.Header)
			if resp.StatusCode == http.StatusFound {
				if loc := resp.Header.Get("Location"); isSafeRelativeRedirect(loc) {
					safe.Set("Location", loc)
					ApplyIsolatedPreviewHeaders(safe, cfg)
				} else {
					return errors.New("invalid preview redirect")
				}
			} else {
				copyPeerHeaders(safe, resp.Header, true, true)
				ApplyIsolatedPreviewHeaders(safe, cfg)
				if resp.StatusCode == http.StatusOK && r.Method == http.MethodGet && strings.HasPrefix(safe.Get("Content-Type"), "text/html") {
					origBody := resp.Body
					data, err := io.ReadAll(io.LimitReader(origBody, maxPreviewRuntimeInjectBytes+1))
					if err != nil {
						_ = origBody.Close()
						return err
					}
					if len(data) <= maxPreviewRuntimeInjectBytes {
						_ = origBody.Close()
						data = InjectHTMLPreviewRuntime(data)
						resp.Body = io.NopCloser(bytes.NewReader(data))
						resp.ContentLength = int64(len(data))
						safe.Del("Content-Length")
					} else {
						resp.Body = struct {
							io.Reader
							io.Closer
						}{Reader: io.MultiReader(bytes.NewReader(data), origBody), Closer: origBody}
					}
				}
			}
			w.Header().Del("Content-Security-Policy")
			w.Header().Del("Access-Control-Allow-Origin")
			for key := range safe {
				w.Header().Del(key)
			}
			resp.Header = safe
			resp.Trailer = nil
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			var he *HTTPError
			if errors.As(err, &he) {
				http.Error(w, he.Message, he.Status)
				return
			}
			http.Error(w, "connection to target device interrupted", http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(w, r)
}
