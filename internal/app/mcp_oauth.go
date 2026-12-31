package app

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"

	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/store"
)

const (
	mcpOAuthFlowTimeout     = 5 * time.Minute
	mcpOAuthHTTPTimeout     = 20 * time.Second
	mcpOAuthRefreshSkewSecs = 30
)

// StoredMCPOAuthTokens persists OAuth 2.1 credentials inside the existing 0600
// mcp-secrets/<id>.json file without exposing secrets to SQLite or clients.
type StoredMCPOAuthTokens struct {
	AccessToken   string   `json:"accessToken,omitempty"`
	RefreshToken  string   `json:"refreshToken,omitempty"`
	TokenType     string   `json:"tokenType,omitempty"`
	ExpiresAt     int64    `json:"expiresAt,omitempty"`
	Issuer        string   `json:"issuer,omitempty"`
	TokenEndpoint string   `json:"tokenEndpoint,omitempty"`
	ClientID      string   `json:"clientId,omitempty"`
	ClientSecret  string   `json:"clientSecret,omitempty"`
	Resource      string   `json:"resource,omitempty"`
	Scopes        []string `json:"scopes,omitempty"`
	NeedsReauth   bool     `json:"needsReauth,omitempty"`
}

func (t *StoredMCPOAuthTokens) isEmpty() bool {
	if t == nil {
		return true
	}
	return t.AccessToken == "" && t.RefreshToken == "" && t.ClientID == "" && t.Issuer == ""
}

func (t *StoredMCPOAuthTokens) isExpiredAt(nowUnix int64) bool {
	if t == nil || t.AccessToken == "" {
		return true
	}
	return t.ExpiresAt > 0 && nowUnix >= t.ExpiresAt-mcpOAuthRefreshSkewSecs
}

type pendingMCPOAuthFlow struct {
	serverID    string
	state       string
	verifier    string
	redirectURI string
	resource    string
	issuer      string
	httpPolicy  mcpOAuthHTTPPolicy
	oauthCfg    oauth2.Config
	scopes      []string
	expiresAt   time.Time
	server      *http.Server
	cancel      context.CancelFunc
}

func (f *pendingMCPOAuthFlow) close() {
	if f == nil {
		return
	}
	if f.cancel != nil {
		f.cancel()
	}
	if f.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = f.server.Shutdown(ctx)
		cancel()
	}
}

type mcpOAuthDiscovery struct {
	Issuer                string
	AuthorizationEndpoint string
	TokenEndpoint         string
	RegistrationEndpoint  string
	Resource              string
	Scopes                []string
}

type mcpAuthChallengeError struct {
	StatusCode      int
	WWWAuthenticate []string
	Message         string
}

func (e *mcpAuthChallengeError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("MCP server requires OAuth authentication (HTTP %d)", e.StatusCode)
}

func isMCPAuthRequiredErr(err error) bool {
	var authErr *mcpAuthChallengeError
	if errors.As(err, &authErr) {
		return true
	}
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "401 unauthorized") || strings.Contains(msg, "status 401")
}

func computeMCPAuthStatus(srv model.MCPServer, secrets mcpSecretsFile) string {
	mode := effectiveMCPAuthMode(srv, secrets)
	if mode != model.MCPAuthModeOAuth {
		if srv.Probe != nil && srv.Probe.AuthRequired {
			return model.MCPAuthStatusNeedsAuth
		}
		return model.MCPAuthStatusNone
	}
	tok := secrets.OAuth
	if tok == nil || (tok.AccessToken == "" && tok.RefreshToken == "") {
		return model.MCPAuthStatusNeedsAuth
	}
	if tok.NeedsReauth {
		return model.MCPAuthStatusNeedsAuth
	}
	nowUnix := time.Now().Unix()
	if tok.ExpiresAt > 0 && nowUnix >= tok.ExpiresAt {
		if tok.RefreshToken != "" {
			return model.MCPAuthStatusAuthenticated
		}
		return model.MCPAuthStatusExpired
	}
	if tok.AccessToken == "" && tok.RefreshToken == "" {
		return model.MCPAuthStatusNeedsAuth
	}
	return model.MCPAuthStatusAuthenticated
}

func effectiveMCPAuthMode(srv model.MCPServer, secrets mcpSecretsFile) string {
	if srv.Transport == "stdio" {
		return model.MCPAuthModeNone
	}
	switch srv.AuthMode {
	case model.MCPAuthModeOAuth:
		return model.MCPAuthModeOAuth
	case model.MCPAuthModeHeaders:
		return model.MCPAuthModeHeaders
	case model.MCPAuthModeNone:
		return model.MCPAuthModeNone
	default:
		if srv.OAuth != nil || (secrets.OAuth != nil && (secrets.OAuth.AccessToken != "" || secrets.OAuth.RefreshToken != "")) {
			return model.MCPAuthModeOAuth
		}
		if len(srv.Headers) > 0 || len(srv.SecretHeaderKeys) > 0 || len(secrets.Headers) > 0 {
			return model.MCPAuthModeHeaders
		}
		return model.MCPAuthModeNone
	}
}

var (
	mcpOAuthCGNATPrefix       = netip.MustParsePrefix("100.64.0.0/10")
	mcpOAuthThisNetworkPrefix = netip.MustParsePrefix("0.0.0.0/8")
	mcpOAuthAlibabaMetaAddr   = netip.MustParseAddr("100.100.100.200")
	mcpOAuthAWSIPv6MetaAddr   = netip.MustParseAddr("fd00:ec2::254")
)

type mcpOAuthHTTPPolicy struct {
	allowLoopback bool
	allowPrivate  bool
}

func parseMCPOAuthAddr(host string) (netip.Addr, bool) {
	trimmed := strings.Trim(strings.TrimSpace(host), "[]")
	if trimmed == "" {
		return netip.Addr{}, false
	}
	addr, err := netip.ParseAddr(trimmed)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.WithZone("").Unmap(), true
}

func isNumericIPv4Label(s string) bool {
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		if len(s) <= 2 {
			return false
		}
		for i := 2; i < len(s); i++ {
			c := s[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
		return true
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// isNonCanonicalIPv4Host detects obfuscated numeric IPv4 host forms accepted by
// browsers or OS resolvers (e.g. decimal "2130706433", hex "0x7f000001", octal
// "0177.0.0.1", or shorthand "127.1") that netip.ParseAddr rejects.
func isNonCanonicalIPv4Host(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" || strings.Contains(h, ":") {
		return false
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return false
	}
	parts := strings.Split(h, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return false
	}
	for _, part := range parts {
		if !isNumericIPv4Label(part) {
			return false
		}
	}
	return true
}

func classifyMCPOAuthAddr(addr netip.Addr) (blockedAlways bool, isLoopback bool, isPrivate bool) {
	addr = addr.WithZone("").Unmap()
	if !addr.IsValid() ||
		addr.IsUnspecified() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		mcpOAuthThisNetworkPrefix.Contains(addr) ||
		addr == mcpOAuthAlibabaMetaAddr ||
		addr == mcpOAuthAWSIPv6MetaAddr {
		return true, false, false
	}
	if addr.IsLoopback() {
		return false, true, false
	}
	if addr.IsPrivate() || mcpOAuthCGNATPrefix.Contains(addr) {
		return false, false, true
	}
	return false, false, false
}

func validateMCPOAuthAddr(addr netip.Addr, policy mcpOAuthHTTPPolicy) error {
	addr = addr.WithZone("").Unmap()
	blockedAlways, isLoop, isPriv := classifyMCPOAuthAddr(addr)
	if blockedAlways {
		return fmt.Errorf("OAuth request to disallowed IP address %s blocked", addr.String())
	}
	if isLoop && !policy.allowLoopback {
		return fmt.Errorf("OAuth request to loopback address %s blocked for remote MCP server", addr.String())
	}
	if isPriv && !policy.allowPrivate {
		return fmt.Errorf("OAuth request to private address %s blocked for public MCP server", addr.String())
	}
	return nil
}

func isLocalMachineAddr(addr netip.Addr) bool {
	addr = addr.WithZone("").Unmap()
	if !addr.IsValid() {
		return false
	}
	if addr.IsLoopback() || addr.IsUnspecified() {
		return true
	}
	ifAddrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, ifa := range ifAddrs {
		var ip net.IP
		switch v := ifa.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if localAddr, ok := netip.AddrFromSlice(ip); ok && localAddr.WithZone("").Unmap() == addr {
			return true
		}
	}
	return false
}

func isLocalMachineHost(host string) bool {
	if isLoopbackHost(host) {
		return true
	}
	if addr, ok := parseMCPOAuthAddr(host); ok {
		return isLocalMachineAddr(addr)
	}
	return false
}

func parseEffectiveURLPort(u *url.URL) (int, bool) {
	if u == nil {
		return 0, false
	}
	if p := u.Port(); p != "" {
		port, err := strconv.Atoi(p)
		if err != nil || port < 1 || port > 65535 {
			return 0, false
		}
		return port, true
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return 80, true
	case "https":
		return 443, true
	default:
		return 0, false
	}
}

func validateMCPOAuthURL(u *url.URL, policy mcpOAuthHTTPPolicy) error {
	if u == nil || u.Hostname() == "" {
		return errors.New("OAuth endpoint URL is invalid")
	}
	scheme := strings.ToLower(u.Scheme)
	host := u.Hostname()
	if isNonCanonicalIPv4Host(host) {
		return fmt.Errorf("OAuth endpoint host %q uses non-canonical IPv4 syntax", host)
	}
	if scheme != "https" {
		if !(policy.allowLoopback && scheme == "http" && isLoopbackHost(host)) {
			return fmt.Errorf("OAuth endpoint must use https:// (got %q)", u.Scheme)
		}
	}
	if !policy.allowLoopback && isLoopbackHost(host) {
		return fmt.Errorf("OAuth request to loopback host %q blocked for remote MCP server", host)
	}
	port, ok := parseEffectiveURLPort(u)
	if !ok {
		return errors.New("OAuth endpoint URL has an invalid port")
	}
	if device.IsInternalPort(port) && isLocalMachineHost(host) {
		return fmt.Errorf("OAuth request to Lever internal port %d blocked", port)
	}
	if addr, ok := parseMCPOAuthAddr(host); ok {
		if err := validateMCPOAuthAddr(addr, policy); err != nil {
			return err
		}
	}
	return nil
}

func policyForResolvedAddrs(addrs []netip.Addr) mcpOAuthHTTPPolicy {
	if len(addrs) == 0 {
		return mcpOAuthHTTPPolicy{}
	}
	hasPrivate, hasBlocked, hasLoop := false, false, false
	for _, addr := range addrs {
		blockedAlways, isLoop, isPriv := classifyMCPOAuthAddr(addr)
		if blockedAlways {
			hasBlocked = true
		}
		if isLoop {
			hasLoop = true
		}
		if isPriv {
			hasPrivate = true
		}
	}
	return mcpOAuthHTTPPolicy{
		allowLoopback: false,
		allowPrivate:  hasPrivate && !hasBlocked && !hasLoop,
	}
}

func deriveMCPOAuthHTTPPolicy(ctx context.Context, serverURL string) mcpOAuthHTTPPolicy {
	u, err := url.Parse(strings.TrimSpace(serverURL))
	if err != nil || u.Hostname() == "" {
		return mcpOAuthHTTPPolicy{}
	}
	host := u.Hostname()
	if isNonCanonicalIPv4Host(host) {
		return mcpOAuthHTTPPolicy{}
	}
	if isLoopbackHost(host) {
		return mcpOAuthHTTPPolicy{allowLoopback: true, allowPrivate: true}
	}
	if addr, ok := parseMCPOAuthAddr(host); ok {
		blockedAlways, isLoop, isPriv := classifyMCPOAuthAddr(addr)
		if !blockedAlways && !isLoop && isPriv {
			return mcpOAuthHTTPPolicy{allowLoopback: false, allowPrivate: true}
		}
		return mcpOAuthHTTPPolicy{}
	}
	// Resolve the configured MCP server host once: if it resolves to an
	// enterprise/intranet private IP (including dual-stack private IPv4 + global
	// IPv6) with no loopback or link-local/metadata addresses, allow private IPs
	// for its OAuth discovery and IdP while still blocking loopback, metadata,
	// and local Lever internal ports.
	if ctx == nil {
		ctx = context.Background()
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ipAddrs, err := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
	if err != nil || len(ipAddrs) == 0 {
		return mcpOAuthHTTPPolicy{}
	}
	resolved := make([]netip.Addr, 0, len(ipAddrs))
	for _, a := range ipAddrs {
		if addr, ok := netip.AddrFromSlice(a.IP); ok {
			resolved = append(resolved, addr.WithZone("").Unmap())
		}
	}
	return policyForResolvedAddrs(resolved)
}

func stripCrossOriginHeaders(h http.Header) {
	if h == nil {
		return
	}
	for k := range h {
		switch http.CanonicalHeaderKey(k) {
		case "Accept", "Accept-Encoding", "Accept-Language", "Content-Type", "User-Agent":
		default:
			h.Del(k)
		}
	}
}

type mcpOAuthRoundTripper struct {
	base   http.RoundTripper
	policy mcpOAuthHTTPPolicy
}

func (t *mcpOAuthRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := validateMCPOAuthURL(req.URL, t.policy); err != nil {
		return nil, err
	}
	return t.base.RoundTrip(req)
}

func mcpOAuthDialContext(policy mcpOAuthHTTPPolicy) func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid OAuth target address %q: %w", addr, err)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("invalid OAuth target port %q", portStr)
		}
		if isNonCanonicalIPv4Host(host) {
			return nil, fmt.Errorf("OAuth target host %q uses non-canonical IPv4 syntax", host)
		}

		var addrs []netip.Addr
		if parsed, ok := parseMCPOAuthAddr(host); ok {
			addrs = []netip.Addr{parsed}
		} else {
			if !policy.allowLoopback && isLoopbackHost(host) {
				return nil, fmt.Errorf("OAuth request to loopback host %q blocked for remote MCP server", host)
			}
			resolved, lookupErr := net.DefaultResolver.LookupIPAddr(ctx, host)
			if lookupErr != nil {
				return nil, lookupErr
			}
			if len(resolved) == 0 {
				return nil, fmt.Errorf("OAuth host %q did not resolve to any IP address", host)
			}
			addrs = make([]netip.Addr, 0, len(resolved))
			for _, ipAddr := range resolved {
				parsed, ok := netip.AddrFromSlice(ipAddr.IP)
				if !ok {
					return nil, fmt.Errorf("OAuth host %q resolved to invalid IP %q", host, ipAddr.IP.String())
				}
				addrs = append(addrs, parsed.WithZone("").Unmap())
			}
		}

		isInternalPort := device.IsInternalPort(port)
		for _, a := range addrs {
			if err := validateMCPOAuthAddr(a, policy); err != nil {
				return nil, err
			}
			if isInternalPort && isLocalMachineAddr(a) {
				return nil, fmt.Errorf("OAuth request to Lever internal port %d blocked", port)
			}
		}

		var lastErr error
		for _, a := range addrs {
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(a.String(), portStr))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}

func mcpOAuthHTTPClient(allowLoopback bool) *http.Client {
	return mcpOAuthHTTPClientForPolicy(mcpOAuthHTTPPolicy{
		allowLoopback: allowLoopback,
		allowPrivate:  allowLoopback,
	})
}

func mcpOAuthHTTPClientForPolicy(policy mcpOAuthHTTPPolicy) *http.Client {
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext:       mcpOAuthDialContext(policy),
	}
	return &http.Client{
		Timeout: mcpOAuthHTTPTimeout,
		Transport: &mcpOAuthRoundTripper{
			base:   transport,
			policy: policy,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if err := validateMCPOAuthURL(req.URL, policy); err != nil {
				return err
			}
			if len(via) > 0 && (!sameParsedURLOrigin(req.URL, via[0].URL) || !sameParsedURLOrigin(req.URL, via[len(via)-1].URL)) {
				stripCrossOriginHeaders(req.Header)
			}
			return nil
		},
	}
}

func wellKnownPRMURLs(rawServerURL string) []string {
	u, err := url.Parse(rawServerURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil
	}
	base := u.Scheme + "://" + u.Host
	cleanPath := strings.TrimRight(u.Path, "/")
	var urls []string
	if cleanPath != "" {
		urls = append(urls, base+"/.well-known/oauth-protected-resource"+cleanPath)
	}
	urls = append(urls, base+"/.well-known/oauth-protected-resource")
	return urls
}

func wellKnownAuthServerURLs(issuer string) []string {
	u, err := url.Parse(issuer)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil
	}
	base := u.Scheme + "://" + u.Host
	cleanPath := strings.TrimRight(u.Path, "/")
	if cleanPath == "" {
		return []string{
			base + "/.well-known/oauth-authorization-server",
			base + "/.well-known/openid-configuration",
		}
	}
	return []string{
		base + "/.well-known/oauth-authorization-server" + cleanPath,
		base + "/.well-known/openid-configuration" + cleanPath,
		base + cleanPath + "/.well-known/openid-configuration",
	}
}

func normalizeURLNoTrailingSlash(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return strings.TrimRight(strings.TrimSpace(raw), "/")
	}
	if u.Path != "/" {
		u.Path = strings.TrimRight(u.Path, "/")
	}
	return u.String()
}

func discoverMCPOAuthMetadata(ctx context.Context, serverURL string, headers map[string]string, cfg *model.MCPOAuthConfig, client *http.Client) (*mcpOAuthDiscovery, error) {
	parsedServer, err := url.Parse(serverURL)
	if err != nil || (parsedServer.Scheme != "http" && parsedServer.Scheme != "https") || parsedServer.Host == "" {
		return nil, invalid("OAuth requires a valid http:// or https:// MCP server URL")
	}
	var policy mcpOAuthHTTPPolicy
	if client != nil {
		if rt, ok := client.Transport.(*mcpOAuthRoundTripper); ok {
			policy = rt.policy
		} else {
			policy = deriveMCPOAuthHTTPPolicy(ctx, serverURL)
		}
	} else {
		policy = deriveMCPOAuthHTTPPolicy(ctx, serverURL)
		client = mcpOAuthHTTPClientForPolicy(policy)
	}
	originURL := parsedServer.Scheme + "://" + parsedServer.Host

	var challengePRMURL string
	var challengeScopes []string

	// Probe the MCP endpoint to collect RFC 9728 WWW-Authenticate hints.
	if probeReq, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, serverURL, nil); reqErr == nil {
		probeReq.Header.Set("Accept", "application/json, text/event-stream")
		for k, v := range headers {
			if !strings.EqualFold(k, "Authorization") {
				probeReq.Header.Set(k, v)
			}
		}
		if resp, doErr := client.Do(probeReq); doErr == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if wwwHeaders := resp.Header.Values("WWW-Authenticate"); len(wwwHeaders) > 0 {
				if challenges, parseErr := oauthex.ParseWWWAuthenticate(wwwHeaders); parseErr == nil {
					for _, ch := range challenges {
						if ch.Scheme != "bearer" {
							continue
						}
						if rm := strings.TrimSpace(ch.Params["resource_metadata"]); rm != "" && challengePRMURL == "" {
							challengePRMURL = rm
						}
						if sc := strings.TrimSpace(ch.Params["scope"]); sc != "" && len(challengeScopes) == 0 {
							challengeScopes = strings.Fields(sc)
						}
					}
				}
			}
		}
	}

	// Build candidate Protected Resource Metadata URLs and expected resource URIs.
	var prmCandidates []string
	if challengePRMURL != "" {
		if resolved, parseErr := parsedServer.Parse(challengePRMURL); parseErr == nil {
			prmCandidates = append(prmCandidates, resolved.String())
		}
	}
	for _, candidate := range wellKnownPRMURLs(serverURL) {
		if !slices.Contains(prmCandidates, candidate) {
			prmCandidates = append(prmCandidates, candidate)
		}
	}

	resourceCandidates := []string{serverURL}
	if trimmed := normalizeURLNoTrailingSlash(serverURL); trimmed != serverURL {
		resourceCandidates = append(resourceCandidates, trimmed)
	}
	if !slices.Contains(resourceCandidates, originURL) {
		resourceCandidates = append(resourceCandidates, originURL)
	}
	if cfg != nil && strings.TrimSpace(cfg.Resource) != "" {
		resourceCandidates = append([]string{strings.TrimSpace(cfg.Resource)}, resourceCandidates...)
	}

	var prm *oauthex.ProtectedResourceMetadata
	for _, metaURL := range prmCandidates {
		for _, resURI := range resourceCandidates {
			meta, metaErr := oauthex.GetProtectedResourceMetadata(ctx, metaURL, resURI, client)
			if metaErr == nil && meta != nil {
				prm = meta
				break
			}
		}
		if prm != nil {
			break
		}
	}

	var issuerCandidates []string
	if prm != nil {
		issuerCandidates = append(issuerCandidates, prm.AuthorizationServers...)
	}
	if !slices.Contains(issuerCandidates, originURL) {
		issuerCandidates = append(issuerCandidates, originURL)
	}

	var authMeta *oauthex.AuthServerMeta
	var resolvedIssuer string
	for _, issuer := range issuerCandidates {
		issuer = strings.TrimSpace(issuer)
		if issuer == "" {
			continue
		}
		for _, metaURL := range wellKnownAuthServerURLs(issuer) {
			meta, metaErr := oauthex.GetAuthServerMeta(ctx, metaURL, issuer, client)
			if metaErr == nil && meta != nil && meta.AuthorizationEndpoint != "" && meta.TokenEndpoint != "" {
				authMeta = meta
				resolvedIssuer = meta.Issuer
				if resolvedIssuer == "" {
					resolvedIssuer = issuer
				}
				break
			}
		}
		if authMeta != nil {
			break
		}
	}
	if authMeta == nil {
		return nil, errors.New("Could not discover OAuth 2.1 authorization server metadata for this MCP server")
	}

	resource := ""
	if cfg != nil && strings.TrimSpace(cfg.Resource) != "" {
		resource = strings.TrimSpace(cfg.Resource)
	} else if prm != nil && prm.Resource != "" {
		resource = prm.Resource
	}

	var scopes []string
	if cfg != nil && len(cfg.Scopes) > 0 {
		scopes = slices.Clone(cfg.Scopes)
	} else if len(challengeScopes) > 0 {
		scopes = challengeScopes
	} else if prm != nil && len(prm.ScopesSupported) > 0 {
		scopes = slices.Clone(prm.ScopesSupported)
	} else if len(authMeta.ScopesSupported) > 0 {
		scopes = slices.Clone(authMeta.ScopesSupported)
	}

	parsedAuth, parseErr := url.Parse(authMeta.AuthorizationEndpoint)
	if parseErr != nil || validateMCPOAuthURL(parsedAuth, policy) != nil {
		return nil, errors.New("OAuth authorization endpoint is not allowed for this MCP server")
	}
	parsedToken, parseErr := url.Parse(authMeta.TokenEndpoint)
	if parseErr != nil || validateMCPOAuthURL(parsedToken, policy) != nil {
		return nil, errors.New("OAuth token endpoint is not allowed for this MCP server")
	}
	regEndpoint := authMeta.RegistrationEndpoint
	if regEndpoint != "" {
		parsedReg, regErr := url.Parse(regEndpoint)
		if regErr != nil || validateMCPOAuthURL(parsedReg, policy) != nil {
			if cfg == nil || strings.TrimSpace(cfg.ClientID) == "" {
				return nil, errors.New("OAuth registration endpoint is not allowed for this MCP server")
			}
			regEndpoint = ""
		}
	}

	return &mcpOAuthDiscovery{
		Issuer:                resolvedIssuer,
		AuthorizationEndpoint: authMeta.AuthorizationEndpoint,
		TokenEndpoint:         authMeta.TokenEndpoint,
		RegistrationEndpoint:  regEndpoint,
		Resource:              resource,
		Scopes:                scopes,
	}, nil
}

func validateMCPOAuthBrowserURL(rawURL string, allowLoopback bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return errors.New("refusing to open invalid authorization URL")
	}
	scheme := strings.ToLower(u.Scheme)
	host := u.Hostname()
	if isNonCanonicalIPv4Host(host) {
		return errors.New("refusing to open non-canonical IPv4 authorization URL")
	}
	if scheme != "https" && !(allowLoopback && scheme == "http" && isLoopbackHost(host)) {
		return errors.New("refusing to open non-HTTPS authorization URL")
	}
	if !allowLoopback && isLoopbackHost(host) {
		return errors.New("refusing to open loopback authorization URL for remote MCP server")
	}
	port, ok := parseEffectiveURLPort(u)
	if !ok || (device.IsInternalPort(port) && isLocalMachineHost(host)) {
		return errors.New("refusing to open disallowed authorization port in browser")
	}
	if addr, ok := parseMCPOAuthAddr(host); ok {
		blockedAlways, isLoop, _ := classifyMCPOAuthAddr(addr)
		if blockedAlways || (isLoop && !allowLoopback) {
			return errors.New("refusing to open disallowed IP authorization URL")
		}
	}
	return nil
}

func openURLInSystemBrowser(rawURL string, allowLoopback bool) error {
	if err := validateMCPOAuthBrowserURL(rawURL, allowLoopback); err != nil {
		return err
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", rawURL)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", rawURL)
	default:
		cmd = exec.Command("xdg-open", rawURL)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func isLoopbackHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if addr, ok := parseMCPOAuthAddr(h); ok {
		return addr.IsLoopback()
	}
	return false
}

func (a *App) oauthRefreshLockFor(id string) *sync.Mutex {
	a.mcpOAuthMu.Lock()
	defer a.mcpOAuthMu.Unlock()
	if a.mcpOAuthRefreshLocks == nil {
		a.mcpOAuthRefreshLocks = map[string]*sync.Mutex{}
	}
	mu := a.mcpOAuthRefreshLocks[id]
	if mu == nil {
		mu = &sync.Mutex{}
		a.mcpOAuthRefreshLocks[id] = mu
	}
	return mu
}

// StartMCPOAuth starts a local OAuth 2.1 PKCE (+ optional RFC 7591 DCR) flow
// for a managed HTTP/SSE MCP server.
func (a *App) StartMCPOAuth(ctx context.Context, id string, openBrowser bool) (model.MCPOAuthStartResult, error) {
	normID, err := normalizeMCPServerID(id)
	if err != nil {
		return model.MCPOAuthStartResult{}, err
	}
	srv, err := store.Get[model.MCPServer](ctx, a.Store.ReadDB(), "SELECT data FROM mcp_servers WHERE id=?", normID)
	if err != nil {
		return model.MCPOAuthStartResult{}, err
	}
	if srv.Transport != "http" && srv.Transport != "sse" {
		return model.MCPOAuthStartResult{}, invalid("OAuth login is only available for HTTP and SSE MCP servers")
	}
	secrets, err := a.readMCPSecrets(normID)
	if err != nil {
		return model.MCPOAuthStartResult{}, err
	}
	resolved, _, expandErr := a.resolveMCPServerForRuntime(srv, secrets)
	if expandErr != nil {
		return model.MCPOAuthStartResult{}, expandErr
	}

	policy := deriveMCPOAuthHTTPPolicy(ctx, resolved.URL)
	httpClient := mcpOAuthHTTPClientForPolicy(policy)
	meta, err := discoverMCPOAuthMetadata(ctx, resolved.URL, resolved.Headers, srv.OAuth, httpClient)
	if err != nil {
		return model.MCPOAuthStartResult{}, err
	}

	callbackPort := 0
	if srv.OAuth != nil && srv.OAuth.CallbackPort > 0 {
		callbackPort = srv.OAuth.CallbackPort
	}
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(callbackPort)))
	if err != nil {
		return model.MCPOAuthStartResult{}, fmt.Errorf("bind OAuth callback port: %w", err)
	}
	unregisterPort := device.RegisterInternalAddr(listener.Addr())
	redirectURI := "http://" + listener.Addr().String() + "/callback"

	clientID := ""
	clientSecret := ""
	if srv.OAuth != nil && strings.TrimSpace(srv.OAuth.ClientID) != "" {
		clientID = strings.TrimSpace(srv.OAuth.ClientID)
	} else if secrets.OAuth != nil && secrets.OAuth.ClientID != "" && secrets.OAuth.Issuer == meta.Issuer && callbackPort > 0 {
		clientID = secrets.OAuth.ClientID
		clientSecret = secrets.OAuth.ClientSecret
	} else if meta.RegistrationEndpoint != "" {
		reg, regErr := oauthex.RegisterClient(ctx, meta.RegistrationEndpoint, &oauthex.ClientRegistrationMetadata{
			RedirectURIs:            []string{redirectURI},
			TokenEndpointAuthMethod: "none",
			GrantTypes:              []string{"authorization_code", "refresh_token"},
			ResponseTypes:           []string{"code"},
			ClientName:              "Lever",
			ApplicationType:         "native",
		}, httpClient)
		if regErr != nil {
			unregisterPort()
			_ = listener.Close()
			return model.MCPOAuthStartResult{}, fmt.Errorf("OAuth dynamic client registration failed: %w", regErr)
		}
		clientID = reg.ClientID
		clientSecret = reg.ClientSecret
	} else {
		unregisterPort()
		_ = listener.Close()
		return model.MCPOAuthStartResult{}, invalid("This OAuth server does not support Dynamic Client Registration; configure an OAuth Client ID first")
	}

	verifier := oauth2.GenerateVerifier()
	state := uuid.NewString()
	oauthCfg := oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURI,
		Scopes:       meta.Scopes,
		Endpoint: oauth2.Endpoint{
			AuthURL:  meta.AuthorizationEndpoint,
			TokenURL: meta.TokenEndpoint,
		},
	}

	authOpts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(verifier)}
	if meta.Resource != "" {
		authOpts = append(authOpts, oauth2.SetAuthURLParam("resource", meta.Resource))
	}
	authorizeURL := oauthCfg.AuthCodeURL(state, authOpts...)
	if err := validateMCPOAuthBrowserURL(authorizeURL, policy.allowLoopback); err != nil {
		unregisterPort()
		_ = listener.Close()
		return model.MCPOAuthStartResult{}, err
	}

	flowCtx, flowCancel := context.WithTimeout(a.ctx, mcpOAuthFlowTimeout)
	expiresAt := time.Now().UTC().Add(mcpOAuthFlowTimeout)
	flow := &pendingMCPOAuthFlow{
		serverID:    normID,
		state:       state,
		verifier:    verifier,
		redirectURI: redirectURI,
		resource:    meta.Resource,
		issuer:      meta.Issuer,
		httpPolicy:  policy,
		oauthCfg:    oauthCfg,
		scopes:      meta.Scopes,
		expiresAt:   expiresAt,
		cancel:      flowCancel,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		a.handleMCPOAuthCallback(w, r, flow)
	})
	flow.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		flowCancel()
		unregisterPort()
		_ = listener.Close()
		return model.MCPOAuthStartResult{}, conflict("Host is shutting down")
	}
	a.mcpOAuthMu.Lock()
	if a.mcpOAuthFlows == nil {
		a.mcpOAuthFlows = map[string]*pendingMCPOAuthFlow{}
	}
	prev := a.mcpOAuthFlows[normID]
	a.mcpOAuthFlows[normID] = flow
	a.mcpOAuthMu.Unlock()
	a.wg.Add(1)
	a.mu.Unlock()
	if prev != nil {
		prev.close()
	}

	go func() {
		defer a.wg.Done()
		defer flowCancel()
		defer unregisterPort()
		defer listener.Close()
		go func() {
			<-flowCtx.Done()
			a.clearMCPOAuthFlow(normID, flow)
			flow.close()
		}()
		if err := flow.server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Warn("MCP OAuth callback server error", "server", normID, "error", err)
		}
	}()

	opened := false
	if openBrowser {
		if a.mcpOAuthOpenBrowser != nil {
			if err := a.mcpOAuthOpenBrowser(authorizeURL); err == nil {
				opened = true
			}
		} else if err := openURLInSystemBrowser(authorizeURL, policy.allowLoopback); err == nil {
			opened = true
		}
	}

	return model.MCPOAuthStartResult{
		AuthorizeURL:   authorizeURL,
		State:          state,
		RedirectURI:    redirectURI,
		ExpiresAt:      expiresAt.Format(time.RFC3339),
		OpenedBrowser:  opened,
		ManualFallback: !opened,
	}, nil
}

func (a *App) clearMCPOAuthFlow(serverID string, target *pendingMCPOAuthFlow) {
	a.mcpOAuthMu.Lock()
	if cur := a.mcpOAuthFlows[serverID]; cur == target {
		delete(a.mcpOAuthFlows, serverID)
	}
	a.mcpOAuthMu.Unlock()
}

func (a *App) handleMCPOAuthCallback(w http.ResponseWriter, r *http.Request, flow *pendingMCPOAuthFlow) {
	q := r.URL.Query()
	gotState := q.Get("state")
	if subtle.ConstantTimeCompare([]byte(gotState), []byte(flow.state)) != 1 {
		writeMCPOAuthResultHTML(w, http.StatusBadRequest, false, "Authorization state mismatch. Please retry from Lever.")
		return
	}
	if errParam := strings.TrimSpace(q.Get("error")); errParam != "" {
		desc := strings.TrimSpace(q.Get("error_description"))
		msg := errParam
		if desc != "" {
			msg += ": " + desc
		}
		a.clearMCPOAuthFlow(flow.serverID, flow)
		go flow.close()
		writeMCPOAuthResultHTML(w, http.StatusBadRequest, false, msg)
		return
	}
	code := strings.TrimSpace(q.Get("code"))
	if code == "" {
		writeMCPOAuthResultHTML(w, http.StatusBadRequest, false, "Missing authorization code.")
		return
	}

	exchangeCtx, cancel := context.WithTimeout(a.ctx, mcpOAuthHTTPTimeout)
	defer cancel()
	exchangeCtx = context.WithValue(exchangeCtx, oauth2.HTTPClient, mcpOAuthHTTPClientForPolicy(flow.httpPolicy))
	exchangeOpts := []oauth2.AuthCodeOption{oauth2.VerifierOption(flow.verifier)}
	if flow.resource != "" {
		exchangeOpts = append(exchangeOpts, oauth2.SetAuthURLParam("resource", flow.resource))
	}
	tok, err := flow.oauthCfg.Exchange(exchangeCtx, code, exchangeOpts...)
	if err != nil {
		writeMCPOAuthResultHTML(w, http.StatusBadGateway, false, "Token exchange failed: "+err.Error())
		return
	}

	if err := a.persistMCPOAuthToken(a.ctx, flow.serverID, flow, tok); err != nil {
		writeMCPOAuthResultHTML(w, http.StatusInternalServerError, false, "Failed to save OAuth token: "+err.Error())
		return
	}

	a.clearMCPOAuthFlow(flow.serverID, flow)
	go flow.close()
	writeMCPOAuthResultHTML(w, http.StatusOK, true, "Connected! You can close this tab and return to Lever.")
}

func (a *App) persistMCPOAuthToken(ctx context.Context, serverID string, flow *pendingMCPOAuthFlow, tok *oauth2.Token) error {
	mu := a.oauthRefreshLockFor(serverID)
	mu.Lock()
	defer mu.Unlock()

	secrets, err := a.readMCPSecrets(serverID)
	if err != nil {
		return err
	}
	var expiresAt int64
	if !tok.Expiry.IsZero() {
		expiresAt = tok.Expiry.Unix()
	}
	refresh := tok.RefreshToken
	if refresh == "" && secrets.OAuth != nil && secrets.OAuth.Issuer == flow.issuer {
		refresh = secrets.OAuth.RefreshToken
	}
	secrets.OAuth = &StoredMCPOAuthTokens{
		AccessToken:   tok.AccessToken,
		RefreshToken:  refresh,
		TokenType:     tok.TokenType,
		ExpiresAt:     expiresAt,
		Issuer:        flow.issuer,
		TokenEndpoint: flow.oauthCfg.Endpoint.TokenURL,
		ClientID:      flow.oauthCfg.ClientID,
		ClientSecret:  flow.oauthCfg.ClientSecret,
		Resource:      flow.resource,
		Scopes:        slices.Clone(flow.scopes),
		NeedsReauth:   false,
	}
	if err := a.writeMCPSecrets(serverID, secrets); err != nil {
		return err
	}

	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		cur, err := store.Get[model.MCPServer](ctx, tx, "SELECT data FROM mcp_servers WHERE id=?", serverID)
		if err != nil {
			return err
		}
		if cur.AuthMode == "" || cur.AuthMode == model.MCPAuthModeNone {
			cur.AuthMode = model.MCPAuthModeOAuth
		}
		if cur.Probe != nil && cur.Probe.AuthRequired {
			cur.Probe = nil
		}
		cur.UpdatedAt = now()
		if _, err := tx.ExecContext(ctx, "UPDATE mcp_servers SET data=? WHERE id=?", store.JSON(cur), serverID); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "mcp-servers"})
	}); err != nil {
		return err
	}
	if a.mcpGateway != nil {
		a.mcpGateway.InvalidateServer(serverID)
	}
	return nil
}

// CancelMCPOAuth stops an in-flight local OAuth callback listener for server id.
func (a *App) CancelMCPOAuth(id string) error {
	normID, err := normalizeMCPServerID(id)
	if err != nil {
		return err
	}
	a.mcpOAuthMu.Lock()
	flow := a.mcpOAuthFlows[normID]
	delete(a.mcpOAuthFlows, normID)
	a.mcpOAuthMu.Unlock()
	if flow != nil {
		flow.close()
	}
	return nil
}

// LogoutMCPOAuth clears stored OAuth tokens for a managed MCP server without deleting the server.
func (a *App) LogoutMCPOAuth(ctx context.Context, id string) (model.MCPServer, error) {
	normID, err := normalizeMCPServerID(id)
	if err != nil {
		return model.MCPServer{}, err
	}
	_ = a.CancelMCPOAuth(normID)

	mu := a.oauthRefreshLockFor(normID)
	mu.Lock()
	secrets, err := a.readMCPSecrets(normID)
	if err == nil {
		secrets.OAuth = nil
		err = a.writeMCPSecrets(normID, secrets)
	}
	mu.Unlock()
	if err != nil {
		return model.MCPServer{}, err
	}

	var updated model.MCPServer
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		cur, err := store.Get[model.MCPServer](ctx, tx, "SELECT data FROM mcp_servers WHERE id=?", normID)
		if err != nil {
			return err
		}
		cur.Probe = nil
		cur.UpdatedAt = now()
		updated = cur
		if _, err := tx.ExecContext(ctx, "UPDATE mcp_servers SET data=? WHERE id=?", store.JSON(cur), normID); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "mcp-servers"})
	})
	if err != nil {
		return model.MCPServer{}, err
	}
	if a.mcpGateway != nil {
		a.mcpGateway.InvalidateServer(normID)
	}
	return a.decorateMCPServer(updated), nil
}

// ensureValidMCPOAuthToken returns a non-expired OAuth bearer token for serverID,
// refreshing via single-flight lock when approaching expiry or forced after a 401.
func (a *App) ensureValidMCPOAuthToken(ctx context.Context, serverID string, forceRefresh bool) (string, error) {
	secrets, err := a.readMCPSecrets(serverID)
	if err != nil {
		return "", err
	}
	tok := secrets.OAuth
	if tok == nil || (tok.AccessToken == "" && tok.RefreshToken == "") {
		return "", nil
	}
	if !forceRefresh && !tok.NeedsReauth && !tok.isExpiredAt(time.Now().Unix()) {
		return tok.AccessToken, nil
	}

	mu := a.oauthRefreshLockFor(serverID)
	mu.Lock()
	defer mu.Unlock()

	secrets, err = a.readMCPSecrets(serverID)
	if err != nil {
		return "", err
	}
	tok = secrets.OAuth
	if tok == nil || (tok.AccessToken == "" && tok.RefreshToken == "") {
		return "", nil
	}
	if !forceRefresh && !tok.NeedsReauth && !tok.isExpiredAt(time.Now().Unix()) {
		return tok.AccessToken, nil
	}
	if tok.RefreshToken == "" || tok.TokenEndpoint == "" || tok.ClientID == "" {
		a.markMCPOAuthNeedsReauthLocked(ctx, serverID, secrets)
		return "", &mcpAuthChallengeError{StatusCode: http.StatusUnauthorized, Message: "OAuth session expired; sign in again"}
	}

	refreshCtx, cancel := context.WithTimeout(ctx, mcpOAuthHTTPTimeout)
	defer cancel()
	policy := mcpOAuthHTTPPolicy{}
	if srv, srvErr := store.Get[model.MCPServer](ctx, a.Store.ReadDB(), "SELECT data FROM mcp_servers WHERE id=?", serverID); srvErr == nil {
		serverURL := srv.URL
		if resolved, _, expErr := a.resolveMCPServerForRuntime(srv, secrets); expErr == nil && resolved.URL != "" {
			serverURL = resolved.URL
		}
		policy = deriveMCPOAuthHTTPPolicy(ctx, serverURL)
	} else if tok.Resource != "" {
		policy = deriveMCPOAuthHTTPPolicy(ctx, tok.Resource)
	}
	refreshCtx = context.WithValue(refreshCtx, oauth2.HTTPClient, mcpOAuthHTTPClientForPolicy(policy))
	cfg := oauth2.Config{
		ClientID:     tok.ClientID,
		ClientSecret: tok.ClientSecret,
		Scopes:       tok.Scopes,
		Endpoint: oauth2.Endpoint{
			TokenURL: tok.TokenEndpoint,
		},
	}
	refreshed, err := cfg.TokenSource(refreshCtx, &oauth2.Token{
		RefreshToken: tok.RefreshToken,
	}).Token()
	if err != nil {
		if isDefinitiveOAuthRefreshError(err) {
			a.markMCPOAuthNeedsReauthLocked(ctx, serverID, secrets)
		}
		return "", &mcpAuthChallengeError{StatusCode: http.StatusUnauthorized, Message: "OAuth token refresh failed; sign in again"}
	}
	if refreshed.AccessToken == "" {
		a.markMCPOAuthNeedsReauthLocked(ctx, serverID, secrets)
		return "", &mcpAuthChallengeError{StatusCode: http.StatusUnauthorized, Message: "OAuth token refresh returned empty token"}
	}
	tok.AccessToken = refreshed.AccessToken
	if refreshed.RefreshToken != "" {
		tok.RefreshToken = refreshed.RefreshToken
	}
	if refreshed.TokenType != "" {
		tok.TokenType = refreshed.TokenType
	}
	if !refreshed.Expiry.IsZero() {
		tok.ExpiresAt = refreshed.Expiry.Unix()
	} else {
		tok.ExpiresAt = 0
	}
	tok.NeedsReauth = false
	secrets.OAuth = tok
	if err := a.writeMCPSecrets(serverID, secrets); err != nil {
		return "", err
	}
	return tok.AccessToken, nil
}

func (a *App) markMCPOAuthNeedsReauthLocked(ctx context.Context, serverID string, secrets mcpSecretsFile) {
	if secrets.OAuth == nil {
		return
	}
	secrets.OAuth.AccessToken = ""
	secrets.OAuth.NeedsReauth = true
	_ = a.writeMCPSecrets(serverID, secrets)
	_ = a.Store.Write(ctx, func(tx *sql.Tx) error {
		return store.Event(tx, model.Event{Type: "mcp-servers"})
	})
}

func isDefinitiveOAuthRefreshError(err error) bool {
	var retrieveErr *oauth2.RetrieveError
	if errors.As(err, &retrieveErr) {
		body := strings.ToLower(string(retrieveErr.Body))
		if strings.Contains(body, "invalid_grant") || strings.Contains(body, "invalid_refresh_token") || strings.Contains(body, "expired_refresh_token") || strings.Contains(body, "invalid_client") {
			return true
		}
		if retrieveErr.Response != nil && (retrieveErr.Response.StatusCode == http.StatusBadRequest || retrieveErr.Response.StatusCode == http.StatusUnauthorized) {
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "invalid_grant")
}

func (a *App) closeMCPOAuthFlows() {
	a.mcpOAuthMu.Lock()
	flows := a.mcpOAuthFlows
	a.mcpOAuthFlows = nil
	a.mcpOAuthMu.Unlock()
	for _, flow := range flows {
		flow.close()
	}
}

func writeMCPOAuthResultHTML(w http.ResponseWriter, status int, ok bool, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	title := "Lever MCP Authorization"
	heading := "Authorization Failed"
	if ok {
		heading = "Authorization Complete"
	}
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>%s</title><style>body{font-family:-apple-system,BlinkMacSystemFont,sans-serif;max-width:440px;margin:14vh auto;padding:0 20px;color:#111;line-height:1.5}h1{font-size:18px;margin:0 0 8px}p{font-size:14px;color:#555;margin:0}@media(prefers-color-scheme:dark){body{background:#111;color:#eee}p{color:#aaa}}</style></head><body><h1>%s</h1><p>%s</p></body></html>`,
		html.EscapeString(title), html.EscapeString(heading), html.EscapeString(message))
}

func parseOAuthConfigInput(in *model.MCPOAuthConfig) (*model.MCPOAuthConfig, error) {
	if in == nil {
		return nil, nil
	}
	out := &model.MCPOAuthConfig{
		ClientID:     strings.TrimSpace(in.ClientID),
		Resource:     strings.TrimSpace(in.Resource),
		CallbackPort: in.CallbackPort,
	}
	if len(out.ClientID) > 512 || strings.ContainsAny(out.ClientID, "\x00\r\n") {
		return nil, invalid("Invalid OAuth client ID")
	}
	if out.Resource != "" {
		u, err := url.Parse(out.Resource)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, invalid("OAuth resource must be a valid http:// or https:// URI")
		}
	}
	if out.CallbackPort < 0 || out.CallbackPort > 65535 {
		return nil, invalid("OAuth callback port must be between 0 and 65535")
	}
	for _, rawScope := range in.Scopes {
		for _, part := range strings.Fields(rawScope) {
			if len(part) > 256 || strings.ContainsAny(part, "\x00\r\n") {
				return nil, invalid("Invalid OAuth scope")
			}
			if !slices.Contains(out.Scopes, part) {
				out.Scopes = append(out.Scopes, part)
			}
		}
	}
	if out.ClientID == "" && out.Resource == "" && out.CallbackPort == 0 && len(out.Scopes) == 0 {
		return nil, nil
	}
	return out, nil
}

func oauthConfigEqual(a, b *model.MCPOAuthConfig) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.ClientID == b.ClientID &&
		a.Resource == b.Resource &&
		a.CallbackPort == b.CallbackPort &&
		slices.Equal(a.Scopes, b.Scopes)
}

func jsonMarshalRaw(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}
