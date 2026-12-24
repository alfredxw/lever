// Package lanclient reads an explicitly shared Chat directly from its Host.
// Discovery only suggests an address. The signed grant pins the TLS identity.
package lanclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sync/singleflight"

	"lever/internal/bonjour"
	p "lever/internal/remoteproto"
)

const (
	lanDialTimeout                 = 1500 * time.Millisecond
	relaySetupTimeout              = 10 * time.Second
	defaultLANFastFallbackTimeout  = 450 * time.Millisecond
	defaultRelayLANReprobeInterval = 30 * time.Second
)

// Transport liveness and per-attempt timeout budgets. Each transport-level
// timeout is strictly shorter than standard caller budgets (Desktop 8s/15s
// overview, Mobile 25s request, ProbeHost 3.5s/10s/15s) so half-open pooled
// HTTP/2 connections fail with a transport error while the caller ctx is still
// alive and can be evicted instead of being misread as caller cancellation.
var (
	lanResponseHeaderTimeout   = 6 * time.Second
	relayResponseHeaderTimeout = 12 * time.Second
	lanHTTP2SendPingTimeout    = 5 * time.Second
	lanHTTP2PingTimeout        = 2 * time.Second
	relayHTTP2SendPingTimeout  = 12 * time.Second
	relayHTTP2PingTimeout      = 5 * time.Second
	cachedLANProbeTimeout      = 2500 * time.Millisecond
	cachedLANOnlyProbeTimeout  = 2 * time.Second
	cachedRelayProbeTimeout    = 5 * time.Second
	cachedSSHProbeTimeout      = 7 * time.Second
)

type probeAttemptBudgets struct {
	lan   time.Duration
	relay time.Duration
	ssh   time.Duration
}

type probeAttemptBudgetsKey struct{}

func withProbeAttemptBudgets(ctx context.Context, b probeAttemptBudgets) context.Context {
	return context.WithValue(ctx, probeAttemptBudgetsKey{}, b)
}

func cachedAttemptBudget(ctx context.Context, r route) time.Duration {
	b, ok := ctx.Value(probeAttemptBudgetsKey{}).(probeAttemptBudgets)
	if !ok {
		return 0
	}
	switch {
	case p.IsRelayAddr(r.address):
		return b.relay
	case p.IsSSHAddr(r.address):
		return b.ssh
	default:
		return b.lan
	}
}

var ErrDiscoveryCoolingDown = errors.New("LAN discovery cooling down")

type disableRelayFallbackKey struct{}
type tryLANUpgradeKey struct{}
type ignoreCooldownKey struct{}

// WithDisableRelayFallback disables automatic Blind Relay fallback for a single
// LAN probe when an online Hub route is already available as the fast fallback.
func WithDisableRelayFallback(ctx context.Context) context.Context {
	return context.WithValue(ctx, disableRelayFallbackKey{}, true)
}

func relayFallbackDisabled(ctx context.Context) bool {
	v, _ := ctx.Value(disableRelayFallbackKey{}).(bool)
	return v
}

// WithTryLANUpgrade allows a cached relay:// route to periodically re-probe
// direct LAN (bounded by LANFastFallbackTimeout) so devices returning to the
// same Wi-Fi automatically upgrade off Blind Relay.
func WithTryLANUpgrade(ctx context.Context) context.Context {
	return context.WithValue(ctx, tryLANUpgradeKey{}, true)
}

func shouldTryLANUpgrade(ctx context.Context) bool {
	v, _ := ctx.Value(tryLANUpgradeKey{}).(bool)
	return v
}

// WithIgnoreCooldown bypasses LAN discovery miss cooldown for a single probe
// (used when no Hub route is available so LAN always gets a chance to rescue
// the node even after a prior Hub-online fast-budget miss).
func WithIgnoreCooldown(ctx context.Context) context.Context {
	return context.WithValue(ctx, ignoreCooldownKey{}, true)
}

func shouldIgnoreCooldown(ctx context.Context) bool {
	v, _ := ctx.Value(ignoreCooldownKey{}).(bool)
	return v
}

type route struct {
	via               *p.ClientState
	address, token    string
	ifaceIndex        int
	grant             p.SignedGrant
	relayReprobeAfter time.Time
}

type resolvedAddr struct {
	addr       string
	ifaceIndex int
}

func routePoolKey(address string, ifaceIndex int, pub []byte) string {
	return address + "|" + strconv.Itoa(ifaceIndex) + "|" + string(pub)
}

type Client struct {
	Discover      func(context.Context, string) (string, error)
	DiscoverAddrs func(context.Context, string) ([]string, error)
	// OnDiscover is invoked before system mDNS discovery (e.g. Android Wi-Fi MulticastLock)
	// without replacing the default Bonjour resolver or disabling LAN miss cooldown.
	OnDiscover func()
	// A signed grant contains public identities. Only the native controller
	// holds the private key needed to use it after an app restart.
	LoadGrant         func(key string) string
	SaveGrant         func(key, token string)
	OnAddressResolved func(st p.ClientState, host, addr string)
	OnNetworkChanged  func()
	DialCustom        func(ctx context.Context, host, addr string) (net.Conn, error)
	// CanDialRelay reports whether a blind relay fallback route is available for host
	// when direct LAN addresses are unreachable or LAN is disabled (e.g. cellular).
	CanDialRelay func(host string) bool
	// LANFastFallbackTimeout bounds how long direct LAN probing waits before
	// failing over to Blind Relay on foreign Wi-Fi networks (default 450ms).
	LANFastFallbackTimeout time.Duration
	// RelayLANReprobeInterval bounds how frequently a cached relay:// route
	// attempts to upgrade back to direct LAN during HostInfo probes (default 30s).
	RelayLANReprobeInterval time.Duration
	mu                      sync.Mutex
	probes                  *hostProbes
	lanDisabled             bool
	routes                  map[string]route
	hints                   map[string][]string
	misses                  map[string]time.Time
	missCounts              map[string]int
	staleSaved              map[string]bool
	transports              map[string]*http.Transport
}

func tlsConfig(pub []byte) *tls.Config {
	return p.LANTLSConfig(pub)
}

func routeKey(st p.ClientState, host string) string {
	return st.Membership.Hub.ID + "/" + st.Membership.SpaceID + "/" + st.Membership.DeviceID + "/" + host
}

func (c *Client) RememberHost(st p.ClientState, host, token string) {
	s, err := p.ParseGrant(token)
	if err != nil || !s.Valid(st.Membership.Hub, host, st.Membership.SpaceID, s.Grant.Policy, time.Now()) || s.Grant.Controller.ID != st.Membership.DeviceID {
		return
	}
	key := routeKey(st, host)
	c.mu.Lock()
	r := c.routes[key]
	if r.grant.Grant.Policy > s.Grant.Policy || (r.grant.Grant.Policy == s.Grant.Policy && r.grant.Grant.Expires >= s.Grant.Expires-120) {
		c.mu.Unlock()
		return
	}
	r.grant, r.token = s, token
	if c.routes == nil {
		c.routes = make(map[string]route)
	}
	c.routes[key] = r
	c.mu.Unlock()
	if c.SaveGrant != nil {
		c.SaveGrant(key, token)
	}
}

// RememberHostAddrs stores Hub-distributed (untrusted) LAN endpoint hints for a
// Host so clients on mDNS-restricted networks can still upgrade directly to LAN
// after verifying the Host's Ed25519 leaf certificate. It returns true when the
// stored non-empty hint set changed.
func (c *Client) RememberHostAddrs(st p.ClientState, host string, addrs []string) bool {
	if host == "" {
		return false
	}
	clean := p.SanitizePeerAddrs(addrs)
	key := routeKey(st, host)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(clean) == 0 {
		delete(c.hints, key)
		return false
	}
	if slices.Equal(c.hints[key], clean) {
		return false
	}
	if c.hints == nil {
		c.hints = make(map[string][]string)
	}
	c.hints[key] = clean
	delete(c.misses, key)
	delete(c.missCounts, key)
	delete(c.staleSaved, key)
	if r, ok := c.routes[key]; ok && p.IsRelayAddr(r.address) {
		r.relayReprobeAfter = time.Time{}
		c.routes[key] = r
	}
	return true
}

// Forget drops grants, hints, and transports from an explicitly detached pairing.
func (c *Client) Forget(st p.ClientState) {
	prefix := st.Membership.Hub.ID + "/" + st.Membership.SpaceID + "/" + st.Membership.DeviceID + "/"
	var closed []*http.Transport
	c.mu.Lock()
	c.resetProbesLocked()
	for key, r := range c.routes {
		if strings.HasPrefix(key, prefix) {
			poolKey := routePoolKey(r.address, r.ifaceIndex, r.grant.Grant.Host.PublicKey)
			if tr := c.transports[poolKey]; tr != nil {
				closed = append(closed, tr)
				delete(c.transports, poolKey)
			}
			delete(c.routes, key)
			delete(c.misses, key)
			delete(c.missCounts, key)
			delete(c.staleSaved, key)
		}
	}
	for key := range c.hints {
		if strings.HasPrefix(key, prefix) {
			delete(c.hints, key)
		}
	}
	c.mu.Unlock()
	for _, tr := range closed {
		tr.CloseIdleConnections()
	}
}

func (c *Client) NetworkChanged() {
	c.mu.Lock()
	c.resetProbesLocked()
	clear(c.misses)
	clear(c.missCounts)
	clear(c.staleSaved)
	for key, r := range c.routes {
		r.address = ""
		r.ifaceIndex = 0
		c.routes[key] = r
	}
	transports := c.transports
	c.transports = nil
	c.mu.Unlock()
	for _, tr := range transports {
		tr.CloseIdleConnections()
	}
	if c.OnNetworkChanged != nil {
		c.OnNetworkChanged()
	}
}

// ActiveRouteAddress returns the currently cached dial address for host (such as
// a LAN ip:port, "ssh://...", or "relay://<hostID>"), or "" if none is cached.
func (c *Client) ActiveRouteAddress(st p.ClientState, host string) string {
	key := routeKey(st, host)
	c.mu.Lock()
	addr := c.routes[key].address
	c.mu.Unlock()
	return addr
}

// ResetIdle closes idle pooled connections and clears discovery backoff without
// dropping verified routes, allowing foreground resume or manual refresh to
// recover cleanly from OS-suspended sockets.
func (c *Client) ResetIdle() {
	c.mu.Lock()
	c.resetProbesLocked()
	clear(c.misses)
	clear(c.missCounts)
	clear(c.staleSaved)
	transports := make([]*http.Transport, 0, len(c.transports))
	for _, tr := range c.transports {
		transports = append(transports, tr)
	}
	c.mu.Unlock()
	for _, tr := range transports {
		tr.CloseIdleConnections()
	}
}

func (c *Client) SetLANAvailable(available bool) {
	c.mu.Lock()
	wasDisabled := c.lanDisabled
	c.lanDisabled = !available
	if available && wasDisabled {
		clear(c.misses)
		clear(c.missCounts)
		clear(c.staleSaved)
	}
	c.mu.Unlock()
}

func (c *Client) LANAvailable() bool {
	c.mu.Lock()
	disabled := c.lanDisabled
	c.mu.Unlock()
	return !disabled
}

func (c *Client) ClearDiscoveryBackoff() {
	c.mu.Lock()
	clear(c.misses)
	clear(c.missCounts)
	clear(c.staleSaved)
	c.mu.Unlock()
}

func (c *Client) recordMissLocked(key string) {
	if c.misses == nil {
		c.misses = map[string]time.Time{}
	}
	if c.missCounts == nil {
		c.missCounts = map[string]int{}
	}
	count := c.missCounts[key] + 1
	c.missCounts[key] = count
	var cooldown time.Duration
	switch {
	case count <= 1:
		cooldown = 15 * time.Second
	case count == 2:
		cooldown = 30 * time.Second
	default:
		cooldown = 60 * time.Second
	}
	c.misses[key] = time.Now().Add(cooldown)
}

// RecordMiss puts host's LAN discovery on progressive cooldown (15s -> 30s -> 60s)
// so foreign Wi-Fi probes do not repeatedly wait for unreachable local addresses
// when Hub is online, while transient same-LAN wake-ups recover quickly.
func (c *Client) RecordMiss(st p.ClientState, host string) {
	if c.Discover != nil || c.DiscoverAddrs != nil {
		return
	}
	key := routeKey(st, host)
	c.mu.Lock()
	c.recordMissLocked(key)
	c.mu.Unlock()
}

func (c *Client) evictTransport(r route) {
	if r.address == "" || len(r.grant.Grant.Host.PublicKey) == 0 {
		return
	}
	poolKey := routePoolKey(r.address, r.ifaceIndex, r.grant.Grant.Host.PublicKey)
	c.mu.Lock()
	stale := c.transports[poolKey]
	if stale != nil {
		delete(c.transports, poolKey)
	}
	c.mu.Unlock()
	if stale != nil {
		stale.CloseIdleConnections()
	}
}

func (c *Client) clearRouteAddress(key string, r route) {
	var stale *http.Transport
	c.mu.Lock()
	if current := c.routes[key]; current.address == r.address && current.ifaceIndex == r.ifaceIndex && current.token == r.token {
		current.address = ""
		current.ifaceIndex = 0
		c.routes[key] = current
	}
	if r.address != "" && len(r.grant.Grant.Host.PublicKey) > 0 {
		poolKey := routePoolKey(r.address, r.ifaceIndex, r.grant.Grant.Host.PublicKey)
		if tr := c.transports[poolKey]; tr != nil {
			stale = tr
			delete(c.transports, poolKey)
		}
	}
	c.mu.Unlock()
	if stale != nil {
		stale.CloseIdleConnections()
	}
}

func (c *Client) dialFuncFor(r route) func(context.Context, string, string) (net.Conn, error) {
	if r.via != nil {
		return func(ctx context.Context, _, _ string) (net.Conn, error) {
			return c.OpenSSHStream(ctx, *r.via, "ssh-shares/"+r.grant.Grant.Host.ID+"/connect")
		}
	}
	if p.IsSSHAddr(r.address) || p.IsRelayAddr(r.address) {
		custom := c.DialCustom
		hostID := r.grant.Grant.Host.ID
		addr := r.address
		return func(ctx context.Context, _, _ string) (net.Conn, error) {
			if custom == nil {
				return nil, errors.New("custom peer transport is not configured")
			}
			// net/http detaches pooled dials from the request deadline. Bound
			// ticket + tunnel setup even if all waiting requests go away.
			if p.IsRelayAddr(addr) {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, relaySetupTimeout)
				defer cancel()
			}
			return custom(ctx, hostID, addr)
		}
	}
	return p.LANDialer(lanDialTimeout, r.ifaceIndex).DialContext
}

func (c *Client) pooledTransport(r route) *http.Transport {
	tKey := routePoolKey(r.address, r.ifaceIndex, r.grant.Grant.Host.PublicKey)
	c.mu.Lock()
	if tr := c.transports[tKey]; tr != nil {
		c.mu.Unlock()
		return tr
	}
	idleTimeout := 60 * time.Second
	respHeaderTimeout := lanResponseHeaderTimeout
	http2Cfg := &http.HTTP2Config{
		SendPingTimeout: lanHTTP2SendPingTimeout,
		PingTimeout:     lanHTTP2PingTimeout,
	}
	if p.IsRelayAddr(r.address) {
		// Keep E2EE Relay HTTP/2 (or HTTP/1.1 Keep-Alive) streams warm across brief
		// background pauses to avoid re-minting connect tickets on every burst.
		idleTimeout = 180 * time.Second
		respHeaderTimeout = relayResponseHeaderTimeout
		http2Cfg = &http.HTTP2Config{
			SendPingTimeout: relayHTTP2SendPingTimeout,
			PingTimeout:     relayHTTP2PingTimeout,
		}
	} else if r.via != nil || p.IsSSHAddr(r.address) {
		respHeaderTimeout = relayResponseHeaderTimeout
		http2Cfg = &http.HTTP2Config{
			SendPingTimeout: relayHTTP2SendPingTimeout,
			PingTimeout:     relayHTTP2PingTimeout,
		}
	}
	tr := &http.Transport{
		DialContext:           c.dialFuncFor(r),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          12,
		MaxIdleConnsPerHost:   6,
		IdleConnTimeout:       idleTimeout,
		ResponseHeaderTimeout: respHeaderTimeout,
		TLSClientConfig:       tlsConfig(r.grant.Grant.Host.PublicKey),
		HTTP2:                 http2Cfg,
	}
	if p.IsRelayAddr(r.address) {
		// A cold burst would otherwise mint one ticket and do two handshakes
		// per request before the first HTTP/2 connection becomes available.
		// Leave a second slot for HTTP/1 peers and long transfers.
		tr.MaxConnsPerHost = 2
		tr.TLSHandshakeTimeout = relaySetupTimeout
	}
	if c.transports == nil {
		c.transports = map[string]*http.Transport{}
	}
	c.transports[tKey] = tr
	c.mu.Unlock()
	return tr
}

func (c *Client) discoverAddrs(ctx context.Context, host string) ([]string, error) {
	if c.OnDiscover != nil {
		c.OnDiscover()
	}
	if c.DiscoverAddrs != nil {
		return c.DiscoverAddrs(ctx, host)
	}
	if c.Discover != nil {
		addr, err := c.Discover(ctx, host)
		if err != nil {
			return nil, err
		}
		if addr == "" {
			return nil, errors.New("Host not on this LAN")
		}
		return []string{addr}, nil
	}
	return bonjour.DiscoverAddrs(ctx, host)
}

func verifyTLSAddr(ctx context.Context, addr string, pub []byte) (int, error) {
	return p.VerifyLANTLS(ctx, addr, pub, lanDialTimeout)
}

func pickReachableAddr(ctx context.Context, addrs []string, pub []byte) (string, int, error) {
	if len(addrs) == 0 {
		return "", 0, errors.New("Host not on this LAN")
	}
	if len(addrs) == 1 {
		if len(p.LANInterfaceIndices(addrs[0])) == 0 {
			return addrs[0], 0, nil
		}
		ifaceIndex, err := verifyTLSAddr(ctx, addrs[0], pub)
		if err != nil {
			return "", 0, err
		}
		return addrs[0], ifaceIndex, nil
	}
	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	winner := make(chan resolvedAddr, 1)
	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)
	for _, addr := range addrs {
		if addr == "" {
			continue
		}
		wg.Add(1)
		go func(candidate string) {
			defer wg.Done()
			ifaceIndex, err := verifyTLSAddr(probeCtx, candidate, pub)
			if err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
				return
			}
			select {
			case winner <- resolvedAddr{addr: candidate, ifaceIndex: ifaceIndex}:
				cancel()
			default:
			}
		}(addr)
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case got := <-winner:
		cancel()
		return got.addr, got.ifaceIndex, nil
	case <-done:
		select {
		case got := <-winner:
			return got.addr, got.ifaceIndex, nil
		default:
		}
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
		if firstErr != nil {
			return "", 0, firstErr
		}
		return "", 0, errors.New("Host not on this LAN")
	}
}

// resolveAddr races Bonjour discovery against remembered/hinted LAN addresses
// using TLS 1.3 leaf-key verification so blackholed addresses from previous
// networks never block discovery on a new LAN, while still connecting
// immediately on networks where mDNS is disabled.
func (c *Client) resolveAddr(ctx context.Context, key, host string, pub []byte, candidates []string, forceDiscover, staleSaved bool, skipAddr string, skipIface int) (string, int, error) {
	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	winner := make(chan resolvedAddr, 1)
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		seen     = map[string]bool{}
		savedSet = map[string]bool{}
		firstErr error
	)
	recordErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		mu.Unlock()
	}
	tryAddr := func(addr string, isSaved bool) {
		if addr == "" {
			return
		}
		mu.Lock()
		if seen[addr] {
			mu.Unlock()
			return
		}
		seen[addr] = true
		if isSaved {
			savedSet[addr] = true
		}
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			ifaceIndex, err := verifyTLSAddr(probeCtx, addr, pub)
			if err == nil {
				select {
				case winner <- resolvedAddr{addr: addr, ifaceIndex: ifaceIndex}:
					cancel()
				default:
				}
				return
			}
			recordErr(err)
		}()
	}

	filtered := make([]string, 0, len(candidates)+1)
	for _, addr := range candidates {
		if addr != "" && !slices.Contains(filtered, addr) {
			filtered = append(filtered, addr)
		}
	}
	// Keep the previously active LAN address in the parallel race (even when it
	// used IP_BOUND_IF or came only from Bonjour): after mobile suspend/resume
	// a pooled TCP socket can die while the host's LAN IP itself is unchanged.
	if skipAddr != "" && !p.IsRelayAddr(skipAddr) && !p.IsSSHAddr(skipAddr) && !slices.Contains(filtered, skipAddr) {
		filtered = append(filtered, skipAddr)
	}
	triedCandidatesUpfront := false
	if len(filtered) > 0 && !staleSaved && (!forceDiscover || skipAddr != "") {
		triedCandidatesUpfront = true
		for _, addr := range filtered {
			tryAddr(addr, true)
		}
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		addrs, err := c.discoverAddrs(probeCtx, host)
		if err != nil {
			recordErr(err)
			if len(filtered) > 0 && !triedCandidatesUpfront && probeCtx.Err() == nil {
				for _, addr := range filtered {
					tryAddr(addr, true)
				}
			}
			return
		}
		for _, addr := range addrs {
			tryAddr(addr, false)
		}
		if len(addrs) == 0 && len(filtered) > 0 && !triedCandidatesUpfront && probeCtx.Err() == nil {
			for _, addr := range filtered {
				tryAddr(addr, true)
			}
		}
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case got := <-winner:
		cancel()
		mu.Lock()
		fromSaved := savedSet[got.addr]
		mu.Unlock()
		if fromSaved {
			c.mu.Lock()
			delete(c.staleSaved, key)
			c.mu.Unlock()
		}
		return got.addr, got.ifaceIndex, nil
	case <-done:
		select {
		case got := <-winner:
			return got.addr, got.ifaceIndex, nil
		default:
		}
		if len(filtered) > 0 && ctx.Err() == nil {
			c.mu.Lock()
			if c.staleSaved == nil {
				c.staleSaved = map[string]bool{}
			}
			c.staleSaved[key] = true
			c.mu.Unlock()
		}
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
		if firstErr != nil {
			return "", 0, firstErr
		}
		return "", 0, errors.New("Host not on this LAN")
	}
}

// VerifyAndPinDirectAddr verifies an existing paired direct Host at one of the
// candidate addresses using TLS 1.3 Ed25519 leaf pinning and a signed /host
// probe, then pins the verified route immediately without re-pairing.
func (c *Client) VerifyAndPinDirectAddr(ctx context.Context, st p.ClientState, host string, candidates []string) (string, p.Device, error) {
	var zero p.Device
	if !st.IsDirect() || host == "" || host != st.Membership.Hub.ID {
		return "", zero, errors.New("不是已配对的局域网直连设备")
	}
	candidates = p.SanitizePeerAddrs(candidates)
	if len(candidates) == 0 {
		return "", zero, errors.New("请输入有效的电脑 IP 或 IP:端口")
	}
	s, err := p.ParseGrant(st.DirectGrant)
	if err != nil || !s.Authentic(st.Membership.Hub, host, st.Membership.SpaceID) || s.Grant.Controller.ID != st.Membership.DeviceID {
		return "", zero, errors.New("缺少局域网直连凭证，请重新扫码配对")
	}
	pub := s.Grant.Host.PublicKey

	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	winner := make(chan resolvedAddr, 1)
	var (
		wg               sync.WaitGroup
		errMu            sync.Mutex
		identityMismatch bool
	)
	for _, candidate := range candidates {
		wg.Add(1)
		go func(addr string) {
			defer wg.Done()
			ifaceIndex, err := verifyTLSAddr(probeCtx, addr, pub)
			if err != nil {
				if errors.Is(err, p.ErrHostIdentityMismatch) {
					errMu.Lock()
					identityMismatch = true
					errMu.Unlock()
				}
				return
			}
			select {
			case winner <- resolvedAddr{addr: addr, ifaceIndex: ifaceIndex}:
				cancel()
			default:
			}
		}(candidate)
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	var verified resolvedAddr
	select {
	case verified = <-winner:
		cancel()
	case <-done:
		select {
		case verified = <-winner:
		default:
			if identityMismatch {
				return "", zero, errors.New("该地址对应的不是这台已配对设备，请确认电脑端显示的直连地址")
			}
			return "", zero, errors.New("无法连接到 " + candidates[0] + "，请确认手机与电脑在同一局域网且电脑端已开启局域网直连")
		}
	}

	r := route{address: verified.addr, ifaceIndex: verified.ifaceIndex, token: st.DirectGrant, grant: s}
	var dev p.Device
	if err := c.direct(ctx, st, r, http.MethodGet, "/host", nil, &dev); err != nil {
		return "", zero, err
	}
	if dev.ID != host || !bytes.Equal(dev.PublicKey, pub) {
		return "", zero, errors.New("该地址对应的不是这台已配对设备，请确认电脑端显示的直连地址")
	}

	key := routeKey(st, host)
	c.mu.Lock()
	if c.routes == nil {
		c.routes = map[string]route{}
	}
	c.routes[key] = r
	delete(c.misses, key)
	delete(c.missCounts, key)
	delete(c.staleSaved, key)
	c.mu.Unlock()
	return verified.addr, dev, nil
}

func (c *Client) readRoute(ctx context.Context, st p.ClientState, host string, renew, forceDiscover bool, skipAddr string, skipIface int) (route, bool, error) {
	// A shared target must never fall through to address discovery, Cloud
	// fallback, or a cached direct grant for the same device.
	if st.Via != nil {
		g, err := p.ParseGrant(st.DirectGrant)
		if err != nil || st.Via.Via != nil || g.Grant.Via == "" || g.Grant.Via != st.Via.Membership.Hub.ID || g.Grant.Controller.ID != st.Membership.DeviceID || !g.Authentic(st.Membership.Hub, host, st.Membership.SpaceID) {
			return route{}, false, errors.New("invalid SSH gateway grant")
		}
		return route{via: st.Via, address: "via://" + g.Grant.Via + "/" + host + "/" + p.Digest([]byte(st.Via.DirectGrant)), token: st.DirectGrant, grant: g}, true, nil
	}
	key := routeKey(st, host)
	c.mu.Lock()
	r := c.routes[key]
	staleSaved := c.staleSaved[key]
	hintAddrs := slices.Clone(c.hints[key])
	c.mu.Unlock()

	if r.token == "" && !renew {
		token := st.DirectGrant
		if token == "" && c.LoadGrant != nil {
			token = c.LoadGrant(key)
		}
		s, err := p.ParseGrant(token)
		if err == nil && s.Authentic(st.Membership.Hub, host, st.Membership.SpaceID) && s.Grant.Controller.ID == st.Membership.DeviceID {
			r.token, r.grant = token, s
		}
	}
	if r.token == "" || renew {
		if r.token == "" {
			return route{}, false, errors.New("缺少直连授权凭证，请重新同步或配对")
		}
		return route{}, false, errors.New("电脑端已撤销此设备的访问授权")
	}

	reprobeInterval := c.RelayLANReprobeInterval
	if reprobeInterval <= 0 {
		reprobeInterval = defaultRelayLANReprobeInterval
	}
	tryRelayUpgrade := !forceDiscover &&
		p.IsRelayAddr(r.address) &&
		shouldTryLANUpgrade(ctx) &&
		!relayFallbackDisabled(ctx) &&
		c.LANAvailable() &&
		!time.Now().Before(r.relayReprobeAfter)

	transportChanged := r.address != "" && p.IsSSHAddr(r.address) != p.IsSSHAddr(st.LANAddr)
	discovered := false
	if r.address == "" || forceDiscover || tryRelayUpgrade || transportChanged {
		discovered = true
		if p.IsSSHAddr(st.LANAddr) {
			if c.DialCustom == nil {
				return route{}, discovered, errors.New("custom peer transport is not configured")
			}
			r.address, r.ifaceIndex, r.relayReprobeAfter = strings.TrimSpace(st.LANAddr), 0, time.Time{}
		} else {
			lanOnlyProbe := relayFallbackDisabled(ctx)
			useDirectCooldown := lanOnlyProbe && !forceDiscover && !shouldIgnoreCooldown(ctx) && c.Discover == nil && c.DiscoverAddrs == nil
			if useDirectCooldown {
				c.mu.Lock()
				until := c.misses[key]
				c.mu.Unlock()
				if time.Now().Before(until) {
					return route{}, false, ErrDiscoveryCoolingDown
				}
			}
			var saved []string
			if host == st.Membership.Hub.ID {
				for _, a := range st.SavedLANAddrs() {
					if !p.IsRelayAddr(a) && !p.IsSSHAddr(a) {
						saved = append(saved, a)
					}
				}
			}
			for _, a := range hintAddrs {
				if !p.IsRelayAddr(a) && !p.IsSSHAddr(a) && !slices.Contains(saved, a) {
					saved = append(saved, a)
				}
			}
			relayAllowed := !lanOnlyProbe && c.DialCustom != nil && !p.IsRelayAddr(skipAddr) && ((c.CanDialRelay != nil && c.CanDialRelay(host)) || p.IsRelayAddr(st.LANAddr))
			var address string
			var ifaceIndex int
			var err error
			if !c.LANAvailable() {
				err = errors.New("LAN unavailable")
			} else if relayAllowed {
				// Happy Eyeballs fast LAN headstart: same-Wi-Fi LAN connects in ~10-80ms;
				// foreign Wi-Fi fails over to Blind Relay in <=450ms instead of blocking 2-3s.
				fastTimeout := c.LANFastFallbackTimeout
				if fastTimeout <= 0 {
					fastTimeout = defaultLANFastFallbackTimeout
				}
				fastCtx, fastCancel := context.WithTimeout(ctx, fastTimeout)
				address, ifaceIndex, err = c.resolveAddr(fastCtx, key, host, r.grant.Grant.Host.PublicKey, saved, forceDiscover, staleSaved, skipAddr, skipIface)
				fastCancel()
			} else {
				address, ifaceIndex, err = c.resolveAddr(ctx, key, host, r.grant.Grant.Host.PublicKey, saved, forceDiscover, staleSaved, skipAddr, skipIface)
			}
			if err != nil {
				// Automatic LAN-first -> E2EE blind relay fallback when direct LAN is unreachable.
				if relayAllowed {
					if p.IsRelayAddr(st.LANAddr) {
						r.address, r.ifaceIndex = strings.TrimSpace(st.LANAddr), 0
					} else {
						r.address, r.ifaceIndex = p.RelayAddrPrefix+host, 0
					}
					r.relayReprobeAfter = time.Now().Add(reprobeInterval)
				} else {
					if useDirectCooldown && ctx.Err() == nil {
						c.mu.Lock()
						c.recordMissLocked(key)
						c.mu.Unlock()
					}
					return route{}, discovered, err
				}
			} else {
				r.address, r.ifaceIndex, r.relayReprobeAfter = address, ifaceIndex, time.Time{}
			}
		}
	}
	c.mu.Lock()
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return route{}, discovered, err
	}
	if c.routes == nil {
		c.routes = map[string]route{}
	}
	c.routes[key] = r
	if r.address != "" && !p.IsRelayAddr(r.address) {
		delete(c.misses, key)
		delete(c.missCounts, key)
	}
	c.mu.Unlock()
	if discovered && !p.IsSSHAddr(r.address) && !p.IsRelayAddr(r.address) && host == st.Membership.Hub.ID && r.address != "" && r.address != st.LANAddr && c.OnAddressResolved != nil {
		c.OnAddressResolved(st, host, r.address)
	}
	return r, discovered, nil
}

// withRoute retries a safe read at most once. A broken Relay stream doesn't
// invalidate the other streams sharing its transport. net/http retires the
// broken connection and the next attempt signs a new request. Half-open pooled
// connections that time out without RST are evicted explicitly so reads can
// failover (LAN -> Relay or fresh Relay/SSH) and subsequent writes never reuse
// the same zombie connection.
func (c *Client) withRoute(ctx context.Context, st p.ClientState, host string, retryRead bool, do func(context.Context, route) error) error {
	r, discovered, err := c.readRoute(ctx, st, host, false, false, "", 0)
	if err != nil {
		return err
	}

	if r.via != nil {
		return do(ctx, r)
	}
	var reused atomic.Bool
	attemptCtx := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			if info.Reused {
				reused.Store(true)
			}
		},
	})
	var attemptCancel context.CancelFunc
	if !discovered {
		if budget := cachedAttemptBudget(ctx, r); budget > 0 {
			if deadline, hasDeadline := ctx.Deadline(); !hasDeadline || time.Until(deadline) > budget {
				attemptCtx, attemptCancel = context.WithTimeout(attemptCtx, budget)
			}
		}
	}
	err = do(attemptCtx, r)
	if attemptCancel != nil {
		attemptCancel()
	}

	var response *p.HTTPError
	if err == nil || ctx.Err() != nil || errors.As(err, &response) {
		return err
	}

	switch {
	case p.IsRelayAddr(r.address) && interruptedStream(err):
		if !retryRead {
			// Do not destroy the entire pooled relay HTTP/2 transport on a single
			// non-GET stream interruption; net/http retires the broken connection
			// automatically while other concurrent streams stay alive.
			return err
		}
		err = do(ctx, r)
	case p.IsRelayAddr(r.address) && reused.Load() && isTimeoutErr(err):
		// A timeout on a reused HTTP/2 connection does not make net/http close
		// the zombie ClientConn (and stream cleanup resets its idle timer).
		// Evict the stale transport immediately; retry safe reads once on a
		// fresh connection without auto-retrying non-idempotent writes.
		c.evictTransport(r)
		if !retryRead {
			return err
		}
		err = do(ctx, r)
	case p.IsSSHAddr(r.address) && reused.Load() && isTimeoutErr(err):
		c.evictTransport(r)
		if !retryRead {
			return err
		}
		err = do(ctx, r)
	default:
		c.clearRouteAddress(routeKey(st, host), r)
		if !retryRead || discovered || p.IsSSHAddr(r.address) {
			return err
		}
		// Re-discover a stale address, allowing a failed LAN route to fall back to Relay.
		fresh, _, discErr := c.readRoute(ctx, st, host, false, true, r.address, r.ifaceIndex)
		if discErr != nil {
			return err
		}
		r = fresh
		err = do(ctx, r)
	}
	if err != nil && ctx.Err() == nil && !errors.As(err, &response) {
		c.clearRouteAddress(routeKey(st, host), r)
	}
	return err
}

func isTimeoutErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func interruptedStream(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}

type hostProbes struct {
	singleflight.Group
	ctx    context.Context
	cancel context.CancelFunc
}

func (c *Client) resetProbesLocked() {
	if c.probes != nil {
		c.probes.cancel()
		c.probes = nil
	}
}

// ProbeHost lets the directory and realtime subscriber share one authenticated
// health check. Only the probe is shared, never a write or a realtime stream.
func (c *Client) ProbeHost(ctx context.Context, st p.ClientState, host string) (p.Device, error) {
	if err := ctx.Err(); err != nil {
		return p.Device{}, err
	}
	noRelay := relayFallbackDisabled(ctx)
	viaRelay := !p.IsSSHAddr(st.LANAddr) && !noRelay && c.DialCustom != nil &&
		(p.IsRelayAddr(st.LANAddr) || (c.CanDialRelay != nil && c.CanDialRelay(host)))
	budget := relaySetupTimeout
	cached := probeAttemptBudgets{
		lan:   cachedLANProbeTimeout,
		relay: cachedRelayProbeTimeout,
	}
	mode := "relay"
	if !viaRelay {
		mode = "lan"
		budget = 3500 * time.Millisecond
		cached = probeAttemptBudgets{lan: cachedLANOnlyProbeTimeout}
		if st.Via != nil || p.IsSSHAddr(st.LANAddr) {
			mode = "ssh"
			budget = 15 * time.Second
			cached = probeAttemptBudgets{ssh: cachedSSHProbeTimeout}
		}
		if noRelay {
			mode += ":norelay"
		}
	}
	c.mu.Lock()
	if c.probes == nil {
		base, cancel := context.WithCancel(context.Background())
		c.probes = &hostProbes{ctx: base, cancel: cancel}
	}
	group := c.probes
	c.mu.Unlock()
	viaGrant := ""
	if st.Via != nil {
		viaGrant = st.Via.DirectGrant
	}
	key := routeKey(st, host) + "\x00" + mode + "\x00" + st.DirectGrant + "\x00" + st.LANAddr + "\x00" + viaGrant
	// A caller leaving the foreground must not cancel another caller's check.
	result := group.DoChan(key, func() (any, error) {
		probe, cancel := context.WithTimeout(group.ctx, budget)
		defer cancel()
		reqCtx := withProbeAttemptBudgets(WithIgnoreCooldown(probe), cached)
		if noRelay {
			reqCtx = WithDisableRelayFallback(reqCtx)
		}
		return c.HostInfo(reqCtx, st, host)
	})
	select {
	case <-ctx.Done():
		return p.Device{}, ctx.Err()
	case r := <-result:
		if group.ctx.Err() != nil {
			return p.Device{}, context.Canceled
		}
		return r.Val.(p.Device), r.Err
	}
}

func (c *Client) HostInfo(ctx context.Context, st p.ClientState, host string) (p.Device, error) {
	var d p.Device
	err := c.withRoute(WithTryLANUpgrade(ctx), st, host, true, func(reqCtx context.Context, r route) error {
		d = p.Device{}
		return c.direct(reqCtx, st, r, http.MethodGet, "/host", nil, &d)
	})
	return d, err
}

// RealtimeTarget holds the resolved LAN Centrifuge WebSocket endpoint and
// TLS/dial configuration pinned to the Host's Ed25519 leaf identity.
type RealtimeTarget struct {
	URL          string
	TLSConfig    *tls.Config
	DialContext  func(ctx context.Context, network, addr string) (net.Conn, error)
	Proxy        func(*http.Request) (*url.URL, error)
	Grant        string
	GrantExpires int64
}

// DirectRealtimeTarget resolves the verified LAN address and Ed25519-pinned
// TLS configuration for connecting a Centrifuge WebSocket client to host's
// `/peer/v1/realtime` endpoint.
func (c *Client) DirectRealtimeTarget(ctx context.Context, st p.ClientState, host string) (RealtimeTarget, error) {
	r, _, err := c.readRoute(ctx, st, host, false, false, "", 0)
	if err != nil {
		return RealtimeTarget{}, err
	}
	q := url.Values{}
	if r.grant.Grant.HubID != "" {
		q.Set("hub", r.grant.Grant.HubID)
	}
	if r.grant.Grant.SpaceID != "" {
		q.Set("space", r.grant.Grant.SpaceID)
	}
	wsHost := r.address
	if r.via != nil || p.IsSSHAddr(wsHost) {
		wsHost = "ssh-peer.invalid"
	} else if p.IsRelayAddr(wsHost) {
		wsHost = "relay-peer.invalid"
	}
	wsURL := "wss://" + wsHost + "/peer/v1/realtime"
	if encoded := q.Encode(); encoded != "" {
		wsURL += "?" + encoded
	}
	return RealtimeTarget{
		URL:          wsURL,
		TLSConfig:    tlsConfig(r.grant.Grant.Host.PublicKey),
		DialContext:  c.dialFuncFor(r),
		Proxy:        func(*http.Request) (*url.URL, error) { return nil, nil },
		Grant:        r.token,
		GrantExpires: r.grant.Grant.Expires,
	}, nil
}

func (c *Client) UnpairDirect(ctx context.Context, st p.ClientState, host string) error {
	var ok bool
	return c.withRoute(ctx, st, host, false, func(reqCtx context.Context, r route) error {
		return c.direct(reqCtx, st, r, http.MethodPost, "/unpair", nil, &ok)
	})
}

func (c *Client) direct(ctx context.Context, st p.ClientState, r route, method, path string, body []byte, out any) error {
	tr := c.pooledTransport(r)
	client, req, err := c.signedLANRequest(ctx, st, r, tr, method, path, body, 20*time.Second)
	if err != nil {
		return err
	}
	return p.Exchange(client, req, out)
}

func isStreamingPeerRequest(path string, headers http.Header) bool {
	if headers.Get("Upgrade") != "" {
		return true
	}
	u, err := url.ParseRequestURI(path)
	cleanPath := path
	if err == nil {
		cleanPath = u.Path
		if strings.HasSuffix(cleanPath, "/composer") || strings.HasSuffix(cleanPath, "/models") {
			ref := u.Query().Get("refresh")
			if ref == "true" || ref == "1" {
				return true
			}
		}
	}
	// Screen capture startup and ICE gathering can outlast the pooled
	// header timeout. The desktop negotiation has its own bounded wait.
	return cleanPath == "/peer/v1/remote-desktop/offer" || strings.HasSuffix(cleanPath, "/events")
}

// OpenPeer keeps a streaming response on its authenticated route. Writes are
// never retried after an ambiguous transport failure.
func (c *Client) OpenPeer(ctx context.Context, st p.ClientState, host, method, path string, body []byte, headers http.Header) (*http.Response, error) {
	streaming := isStreamingPeerRequest(path, headers)
	var resp *http.Response
	err := c.withRoute(ctx, st, host, method == http.MethodGet && !streaming, func(reqCtx context.Context, r route) error {
		var tr *http.Transport
		if !streaming {
			tr = c.pooledTransport(r)
		}
		client, req, err := c.signedLANRequest(reqCtx, st, r, tr, method, path, body, 0)
		if err != nil {
			return err
		}
		p.CopyPeerRequest(req.Header, headers, req.URL.Path)
		// Keep validators local to the native reader. The browser proxy strips these headers.
		if method == http.MethodGet && headers.Get(p.HeaderRevalidate) == "1" {
			req.Header.Set(p.HeaderRevalidate, "1")
			if tag := headers.Get("If-None-Match"); tag != "" {
				req.Header.Set("If-None-Match", tag)
			}
		}
		resp, err = client.Do(req)
		return err
	})
	return resp, err
}

func (c *Client) signedLANRequest(ctx context.Context, st p.ClientState, r route, pooled *http.Transport, method, path string, body []byte, timeout time.Duration) (*http.Client, *http.Request, error) {
	tr := pooled
	if tr == nil {
		tr = &http.Transport{
			DialContext:       c.dialFuncFor(r),
			DisableKeepAlives: true,
			TLSClientConfig:   tlsConfig(r.grant.Grant.Host.PublicKey),
		}
	}
	client := http.Client{Timeout: timeout, CheckRedirect: p.Client.CheckRedirect, Transport: tr}
	u, err := url.ParseRequestURI(path)
	if err != nil {
		return nil, nil, err
	}
	u.Scheme = "https"
	u.Host = r.address
	if r.via != nil || p.IsSSHAddr(r.address) {
		u.Host = "ssh-peer.invalid"
	} else if p.IsRelayAddr(r.address) {
		u.Host = "relay-peer.invalid"
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	p.Sign(req, r.token, st.Key, body)
	return &client, req, nil
}
