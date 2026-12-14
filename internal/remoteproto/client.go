package remoteproto

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

type ClientState struct {
	DirectGrant  string             `json:"directGrant,omitempty"`
	Origin       string             `json:"origin"`
	Direct       bool               `json:"direct,omitempty"`
	LANAddr      string             `json:"lanAddr,omitempty"`
	LANAddrs     []string           `json:"lanAddrs,omitempty"`
	HostName     string             `json:"hostName,omitempty"`
	HostPlatform string             `json:"hostPlatform,omitempty"`
	Membership   Membership         `json:"membership"`
	Key          ed25519.PrivateKey `json:"key"`
}

func (s ClientState) IsDirect() bool { return s.Direct || s.Origin == "" }

// SavedLANAddrs returns the deduplicated, most-recently-verified LAN addresses
// for a direct peer, starting with LANAddr followed by historical LANAddrs.
func (s ClientState) SavedLANAddrs() []string {
	out := make([]string, 0, len(s.LANAddrs)+1)
	seen := make(map[string]bool, len(s.LANAddrs)+1)
	add := func(addr string) {
		addr = strings.TrimSpace(addr)
		if addr == "" || seen[addr] || !ValidPeerAddress(addr) || len(out) >= MaxSavedLANAddrs {
			return
		}
		seen[addr] = true
		out = append(out, addr)
	}
	add(s.LANAddr)
	for _, addr := range s.LANAddrs {
		add(addr)
	}
	return out
}

// RememberLANAddr promotes addr to the head of the peer's remembered LAN
// address list (LRU, capped at MaxSavedLANAddrs). Returns false when the
// primary address is unchanged and already at the head.
func (s *ClientState) RememberLANAddr(addr string) bool {
	addr = strings.TrimSpace(addr)
	if !ValidPeerAddress(addr) {
		return false
	}
	if s.LANAddr == addr && (len(s.LANAddrs) == 0 || s.LANAddrs[0] == addr) {
		return false
	}
	prev := s.SavedLANAddrs()
	next := make([]string, 0, min(len(prev)+1, MaxSavedLANAddrs))
	next = append(next, addr)
	for _, item := range prev {
		if item == addr {
			continue
		}
		if len(next) >= MaxSavedLANAddrs {
			break
		}
		next = append(next, item)
	}
	if s.LANAddr == addr && slices.Equal(s.LANAddrs, next) {
		return false
	}
	s.LANAddr = addr
	s.LANAddrs = next
	return true
}

// MergeLANAddrs appends older known LAN addresses after the current head,
// preserving remembered environments when an existing peer is refreshed.
func (s *ClientState) MergeLANAddrs(addrs []string) {
	combined := s.SavedLANAddrs()
	seen := make(map[string]bool, len(combined)+len(addrs))
	for _, a := range combined {
		seen[a] = true
	}
	for _, raw := range addrs {
		addr := strings.TrimSpace(raw)
		if addr == "" || seen[addr] || !ValidPeerAddress(addr) || len(combined) >= MaxSavedLANAddrs {
			continue
		}
		seen[addr] = true
		combined = append(combined, addr)
	}
	if len(combined) > 0 {
		s.LANAddr = combined[0]
		s.LANAddrs = combined
	}
}

func Pair(ctx context.Context, origin string, in PairInput, key ed25519.PrivateKey) (ClientState, error) {
	return PairWithPin(ctx, origin, "", in, key)
}

func PairWithPin(ctx context.Context, origin, tlsPin string, in PairInput, key ed25519.PrivateKey) (ClientState, error) {
	var state ClientState
	base, err := Origin(origin)
	if err != nil {
		return state, err
	}
	tlsPin = strings.TrimSpace(tlsPin)
	if tlsPin != "" {
		if !ValidTLSPin(tlsPin) {
			return state, errors.New("invalid Hub TLS fingerprint")
		}
		if !strings.HasPrefix(base, "https://") {
			return state, errors.New("pinned Hub pairing requires an HTTPS Hub origin")
		}
	}
	in.Sign(key)
	body, err := json.Marshal(in)
	if err != nil {
		return state, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", base+"/api/pair", bytes.NewReader(body))
	if err != nil {
		return state, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := Client
	if tlsPin != "" {
		client = PinnedClient(tlsPin)
	}
	var m Membership
	if err = Exchange(client, req, &m); err != nil {
		return state, err
	}
	if m.DeviceID != in.ID || m.Role != in.Role || len(m.Hub.PublicKey) != ed25519.PublicKeySize || m.Hub.ID == "" || m.SpaceID == "" || len(m.Token) != 43 {
		return state, errors.New("invalid pairing receipt")
	}
	// Only trust the out-of-band pairing pin supplied by the caller.
	m.TLSPin = tlsPin
	return ClientState{Origin: base, Membership: m, Key: key}, nil
}

func (s ClientState) TLSConfig() *tls.Config {
	if s.Membership.TLSPin != "" {
		return PinnedTLSConfig(s.Membership.TLSPin)
	}
	return HubTLSConfig()
}

func (s ClientState) Transport() http.RoundTripper {
	if s.Membership.TLSPin != "" {
		return PinnedTransport(s.Membership.TLSPin)
	}
	if Client.Transport != nil {
		return Client.Transport
	}
	return http.DefaultTransport
}

func (s ClientState) HTTPClient() *http.Client {
	if s.Membership.TLSPin != "" {
		return PinnedClient(s.Membership.TLSPin)
	}
	return Client
}

// StreamingClient returns a client without the short request timeout for
// long-lived SSE and WebSocket connections to the Hub.
func (s ClientState) StreamingClient() *http.Client {
	return &http.Client{
		CheckRedirect: Client.CheckRedirect,
		Transport:     s.Transport(),
	}
}

// HTTP1StreamingClient forces HTTP/1.1 ALPN so RFC 6455 `101 Switching Protocols`
// WebSocket upgrades succeed even when the Hub or reverse proxy advertises HTTP/2.
func (s ClientState) HTTP1StreamingClient() *http.Client {
	base := s.Transport()
	if tr, ok := base.(*http.Transport); ok {
		cloned := tr.Clone()
		cloned.ForceAttemptHTTP2 = false
		cloned.HTTP2 = nil
		cloned.TLSNextProto = make(map[string]func(string, *tls.Conn) http.RoundTripper)
		if cloned.TLSClientConfig != nil {
			cfg := cloned.TLSClientConfig.Clone()
			cfg.NextProtos = []string{"http/1.1"}
			cloned.TLSClientConfig = cfg
		} else {
			cloned.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}}
		}
		base = cloned
	}
	return &http.Client{
		CheckRedirect: Client.CheckRedirect,
		Transport:     base,
	}
}

func (s ClientState) CloseIdleConnections() {
	if tr, ok := s.Transport().(*http.Transport); ok {
		tr.CloseIdleConnections()
	}
}

func (s ClientState) SpacePath() string { return "/api/spaces/" + url.PathEscape(s.Membership.SpaceID) }
func (s ClientState) Request(ctx context.Context, method, path string, body []byte) (*http.Request, error) {
	if len(s.Key) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid device key")
	}
	u, err := url.ParseRequestURI(path)
	if err != nil {
		return nil, err
	}
	syncPath := u.Path == "/ws/tunnel"
	if u.IsAbs() || u.Host != "" || strings.Contains(u.Path, "..") || (!syncPath && u.Path != "/api/me" && !strings.HasPrefix(u.Path, s.SpacePath()+"/")) {
		return nil, errors.New("request outside paired space")
	}
	req, err := http.NewRequestWithContext(ctx, method, s.Origin+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	Sign(req, s.Membership.Token, s.Key, body)
	return req, nil
}
func isIdempotentMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete, http.MethodOptions:
		return true
	default:
		return false
	}
}

func (s ClientState) Do(ctx context.Context, method, path string, body, out any) error {
	var raw []byte
	var err error
	if body != nil {
		raw, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	return s.DoRaw(ctx, method, path, raw, nil, out)
}

// DoRaw sends a signed Hub request with optional extra headers and retries once
// on a fresh connection when an idempotent request hits a stale-connection
// transport error (such as io.EOF or ECONNRESET).
func (s ClientState) DoRaw(ctx context.Context, method, path string, raw []byte, headers http.Header, out any) error {
	return s.doRaw(ctx, method, path, raw, headers, out, isIdempotentMethod(method))
}

// DoRawIdempotent behaves like DoRaw, additionally allowing a single
// fresh-connection retry for idempotent PATCH/POST endpoints.
func (s ClientState) DoRawIdempotent(ctx context.Context, method, path string, raw []byte, headers http.Header, out any) error {
	return s.doRaw(ctx, method, path, raw, headers, out, true)
}

func (s ClientState) doRaw(ctx context.Context, method, path string, raw []byte, headers http.Header, out any, retryOnStale bool) error {
	sendOnce := func() error {
		req, err := s.Request(ctx, method, path, raw)
		if err != nil {
			return err
		}
		for k, vals := range headers {
			if len(vals) == 0 {
				continue
			}
			req.Header.Del(k)
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}
		return Exchange(s.HTTPClient(), req, out)
	}
	err := sendOnce()
	if err != nil && retryOnStale && ctx.Err() == nil && IsRetryableTransportError(err) {
		s.CloseIdleConnections()
		return sendOnce()
	}
	return err
}
