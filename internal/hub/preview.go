package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	p "lever/internal/remoteproto"
	"lever/internal/tunnelmux"
)

const (
	maxHubPreviewSessions = 512
	hubPreviewSessionTTL  = time.Hour
)

type hubPreviewSession struct {
	userID       string
	deviceID     string
	sessionID    string
	spaceID      string
	nodeID       string
	peerPrefix   string
	parentOrigin string
	lastUsed     time.Time
}

// SetPreviewOrigin configures an optional dedicated origin (for example
// https://preview.hub.example.com) used to serve isolated HTML previews with
// full origin-scoped web capabilities. When empty, Hub falls back to
// single-domain /p/{token}/ serving with an opaque CSP sandbox.
func (h *Hub) SetPreviewOrigin(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		h.mu.Lock()
		h.previewOrigin = ""
		h.previewHost = ""
		h.mu.Unlock()
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("preview origin must be a bare scheme://host[:port] origin")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && p.Loopback(u.Hostname())) {
		return errors.New("preview origin must use https (or loopback http)")
	}
	origin := u.Scheme + "://" + u.Host
	h.mu.Lock()
	h.previewOrigin = origin
	h.previewHost = u.Host
	h.mu.Unlock()
	return nil
}

func (h *Hub) PreviewOrigin() (origin, host string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.previewOrigin, h.previewHost
}

func (h *Hub) requestOrigin(r *http.Request) string {
	if origin := r.Header.Get("Origin"); origin != "" {
		if u, err := url.Parse(origin); err == nil && u.Host == r.Host && (u.Scheme == "https" || (u.Scheme == "http" && p.Loopback(u.Hostname()))) {
			return u.Scheme + "://" + u.Host
		}
	}
	scheme := "http"
	if r.TLS != nil || !p.Loopback(hostOnly(r.Host)) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func hostOnly(hostport string) string {
	u := url.URL{Host: hostport}
	return u.Hostname()
}

func (h *Hub) issuePreviewURL(r *http.Request, a principal, spaceID, nodeID, peerPrefix, escapedAsset string) (string, bool) {
	if a.session == "" && a.device == "" {
		return "", false
	}
	previewOrigin, _ := h.PreviewOrigin()
	now := time.Now()
	token := p.Token()
	entry := &hubPreviewSession{
		userID:       a.user,
		deviceID:     a.device,
		sessionID:    a.session,
		spaceID:      spaceID,
		nodeID:       nodeID,
		peerPrefix:   peerPrefix,
		parentOrigin: h.requestOrigin(r),
		lastUsed:     now,
	}

	h.previewsMu.Lock()
	if h.previews == nil {
		h.previews = make(map[string]*hubPreviewSession)
	}
	for k, existing := range h.previews {
		if now.Sub(existing.lastUsed) > hubPreviewSessionTTL {
			delete(h.previews, k)
		}
	}
	if len(h.previews) >= maxHubPreviewSessions {
		var oldestKey string
		var oldestTime time.Time
		for k, existing := range h.previews {
			if oldestKey == "" || existing.lastUsed.Before(oldestTime) {
				oldestKey, oldestTime = k, existing.lastUsed
			}
		}
		if oldestKey != "" {
			delete(h.previews, oldestKey)
		}
	}
	h.previews[token] = entry
	h.previewsMu.Unlock()

	if previewOrigin != "" {
		return previewOrigin + "/p/" + token + "/" + escapedAsset, true
	}
	return "/p/" + token + "/" + escapedAsset, true
}

func (h *Hub) revokePreviewSessions(sessionID string) {
	if sessionID == "" {
		return
	}
	h.previewsMu.Lock()
	for k, entry := range h.previews {
		if entry.sessionID == sessionID {
			delete(h.previews, k)
		}
	}
	h.previewsMu.Unlock()
}

func (h *Hub) revokePreviewDevice(deviceID string) {
	if deviceID == "" {
		return
	}
	h.previewsMu.Lock()
	for k, entry := range h.previews {
		if entry.deviceID == deviceID || entry.nodeID == deviceID {
			delete(h.previews, k)
		}
	}
	h.previewsMu.Unlock()
}

func (h *Hub) servePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	token := r.PathValue("token")
	asset := r.PathValue("asset")
	now := time.Now()

	h.previewsMu.Lock()
	sess, ok := h.previews[token]
	var entry hubPreviewSession
	if ok {
		if now.Sub(sess.lastUsed) > hubPreviewSessionTTL {
			delete(h.previews, token)
			ok = false
		} else {
			sess.lastUsed = now
			entry = *sess
		}
	}
	h.previewsMu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}

	// Re-verify the issuing browser session or controller device is still active.
	var active bool
	if entry.sessionID != "" {
		_ = h.rdb().QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM sessions WHERE id=? AND user_id=? AND expires>?)", entry.sessionID, entry.userID, now.Unix()).Scan(&active)
	} else if entry.deviceID != "" {
		_ = h.rdb().QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM devices WHERE space_id=? AND id=? AND user_id=? AND revoked=0)", entry.spaceID, entry.deviceID, entry.userID).Scan(&active)
	}
	if !active {
		h.previewsMu.Lock()
		delete(h.previews, token)
		h.previewsMu.Unlock()
		http.NotFound(w, r)
		return
	}

	var raw string
	var draining bool
	err := h.rdb().QueryRowContext(r.Context(), `SELECT d.node,d.draining FROM devices d JOIN spaces s ON s.id=d.space_id
		JOIN memberships m ON m.space_id=s.id AND m.user_id=d.user_id
		WHERE d.space_id=? AND d.id=? AND d.user_id=? AND s.kind='personal' AND d.revoked=0 AND d.role IN ('workstation','executor')`,
		entry.spaceID, entry.nodeID, entry.userID).Scan(&raw, &draining)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var node p.NodeDescriptor
	if json.Unmarshal([]byte(raw), &node) != nil || !node.Supports(p.FeaturePeer) {
		http.Error(w, "target device needs a Lever upgrade", http.StatusUpgradeRequired)
		return
	}

	k := deviceKey{entry.spaceID, entry.nodeID}
	h.mu.Lock()
	var session tunnelmux.Session
	var transport *http.Transport
	if l := h.links[k]; l != nil {
		session = l.session
		transport = l.pooledTransport(false)
	}
	h.mu.Unlock()
	if session == nil {
		http.Error(w, "target device is offline", http.StatusServiceUnavailable)
		return
	}
	if transport == nil {
		transport = ownerTransportWithTimeout(session, 30*time.Second)
		defer transport.CloseIdleConnections()
	}

	_, previewHost := h.PreviewOrigin()
	cfg := p.IsolatedPreviewConfig{
		IsolatedOrigin: previewHost != "",
		FrameAncestors: entry.parentOrigin,
	}
	p.ServeIsolatedPeerPreview(w, r, entry.peerPrefix+asset, cfg, func(out *http.Request) (*http.Response, error) {
		out.Header.Set("X-Lever-Actor-User", entry.userID)
		out.Header.Set("X-Lever-Actor-Node", entry.deviceID)
		if draining {
			out.Header.Set("X-Lever-Draining", "1")
		}
		return transport.RoundTrip(out)
	})
}
