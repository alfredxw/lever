// Package multinode routes a resource to its owning device. UI requests never
// choose an address and cannot fall through to the local HTTP server.
package multinode

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"lever/internal/cloudclient"
	"lever/internal/lanclient"
	"lever/internal/model"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
)

const (
	defaultOnDemandReprobeMinGap = 1500 * time.Millisecond

	AccessModeCloud           = "cloud"
	AccessModeStandaloneRelay = "standalone_relay"
	AccessModeLANOnly         = "lan_only"
	AccessModeSSH             = "ssh"

	DisconnectCloudAuthExpired = "cloud_auth_expired"
	DisconnectCloudUnreachable = "cloud_unreachable"
	DisconnectRelayTimeout     = "relay_timeout"
	DisconnectRelayUnreachable = "relay_unreachable"
	DisconnectHostOffline      = "host_offline"
	DisconnectLANUnreachable   = "lan_unreachable"
	DisconnectSSHUnreachable   = "ssh_unreachable"
	DisconnectRevoked          = "revoked"
	DisconnectDenied           = "denied"
)

type Target struct {
	Info p.Device
	LAN  *p.ClientState
}
type Status struct {
	Denied  bool `json:"-"`
	Revoked bool `json:"-"`
	p.NodeDescriptor
	Route            string `json:"route"`
	RTT              int64  `json:"rttMs"`
	AccessMode       string `json:"accessMode,omitempty"`
	CloudManaged     bool   `json:"cloudManaged,omitempty"`
	LastRoute        string `json:"lastRoute,omitempty"`
	DisconnectStage  string `json:"disconnectStage,omitempty"`
	DisconnectReason string `json:"disconnectReason,omitempty"`
	LastSeenAt       string `json:"lastSeenAt,omitempty"`
}
type Node struct {
	shares               []p.SSHShare
	lastRoute            string
	mu                   sync.RWMutex
	target               Target
	lan                  *lanclient.Client
	status               Status
	lastSwitch, lastSeen time.Time
	reprobeMinGap        time.Duration
	onRouteChanged       func()
	probingDone          chan struct{}
	lastProbeFailedAt    time.Time
	openFailures         int
	mobileReads          map[context.Context]context.CancelFunc
	mobileOverview       mobileSnapshot
	mobileHistory        map[string]mobileSnapshot
	mobileHistoryLRU     []string
	hintUpgradePending   atomic.Bool
}

func (n *Node) ConsumeHintUpgrade() bool {
	return n.hintUpgradePending.Swap(false)
}

func New(t Target, lan *lanclient.Client) *Node { return &Node{target: t, lan: lan} }
func (n *Node) Update(t Target) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.target.LAN == nil || t.LAN == nil || n.target.LAN.DirectGrant != t.LAN.DirectGrant {
		n.shares = nil
	}
	n.target = t
}
func (n *Node) Status() Status { n.mu.RLock(); defer n.mu.RUnlock(); return n.status }
func (n *Node) ResetRouteHysteresis() {
	n.mu.Lock()
	n.lastProbeFailedAt = time.Time{}
	n.mu.Unlock()
}

func (n *Node) notifyRouteChanged() {
	n.mu.RLock()
	fn := n.onRouteChanged
	n.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (n *Node) DirectGrant() string {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if n.target.LAN == nil {
		return ""
	}
	return n.target.LAN.DirectGrant
}
func (n *Node) DirectState() (p.ClientState, bool) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if n.target.LAN == nil {
		return p.ClientState{}, false
	}
	return *n.target.LAN, true
}
func isValidLANDevice(direct p.Device, info p.Device) bool {
	return direct.Node != nil && direct.Node.Supports(p.FeaturePeer) && bytes.Equal(direct.PublicKey, info.PublicKey) && direct.ID == info.ID
}

func (n *Node) Probe(ctx context.Context) {
	n.mu.Lock()
	if done := n.probingDone; done != nil {
		n.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-done:
		}
		return
	}
	done := make(chan struct{})
	n.probingDone = done
	n.mu.Unlock()
	n.probe(ctx, done)
}

func (n *Node) probe(ctx context.Context, done chan struct{}) {
	defer func() {
		n.mu.Lock()
		n.probingDone = nil
		close(done)
		n.mu.Unlock()
	}()
	n.mu.RLock()
	t := n.target
	n.mu.RUnlock()

	start := time.Now()
	var direct p.Device
	var directErr error
	st := t.LAN
	tryLAN := st != nil && n.lan != nil
	if tryLAN {
		direct, directErr = n.lan.ProbeHost(ctx, *st, t.Info.ID)
	}
	if errors.Is(directErr, context.Canceled) || (ctx.Err() != nil && errors.Is(directErr, ctx.Err())) {
		// A cancelled refresh says nothing about reachability.
		return
	}
	n.recordProbe(t, direct, directErr, time.Since(start))
}

func (n *Node) accessModeFor(t Target) (string, bool) {
	st := t.LAN
	if st == nil {
		return AccessModeLANOnly, false
	}
	if st.Via != nil {
		return "via", false
	}
	if p.IsSSHAddr(st.LANAddr) {
		return AccessModeSSH, false
	}
	if strings.TrimSpace(st.CloudAccountID) != "" {
		return AccessModeCloud, true
	}
	if p.IsRelayAddr(st.LANAddr) || (n.lan != nil && n.lan.CanDialRelay != nil && n.lan.CanDialRelay(t.Info.ID)) {
		return AccessModeStandaloneRelay, false
	}
	return AccessModeLANOnly, false
}

func classifyDisconnect(err error, accessMode string) (stage, reason string) {
	if err == nil {
		return "", ""
	}
	reason = strings.TrimSpace(err.Error())
	// The outer HTTP URL names a virtual peer, never the Relay endpoint.
	var requestErr *url.Error
	relayRequest := false
	if errors.As(err, &requestErr) {
		if u, parseErr := url.Parse(requestErr.URL); parseErr == nil && u.Hostname() == "relay-peer.invalid" {
			relayRequest = true
			reason = strings.TrimSpace(requestErr.Err.Error())
		}
	}
	var te *p.TransportError
	if errors.As(err, &te) && te.Stage != "" {
		return te.Stage, reason
	}
	// An overall deadline cannot identify which hop failed.
	if relayRequest && (errors.Is(err, context.DeadlineExceeded) || requestErr.Timeout()) {
		return DisconnectRelayTimeout, ""
	}
	var he *p.HTTPError
	if errors.As(err, &he) {
		if he.Revoked {
			return DisconnectRevoked, reason
		}
		if he.Status == 401 || he.Status == 403 {
			return DisconnectDenied, reason
		}
	}
	if cloudclient.IsDefinitiveAuthError(err) {
		return DisconnectCloudAuthExpired, reason
	}
	var ce *cloudclient.APIError
	if errors.As(err, &ce) {
		return DisconnectCloudUnreachable, reason
	}
	var rce relay.ConnectError
	if errors.As(err, &rce) {
		if rce.Status == http.StatusServiceUnavailable || strings.Contains(strings.ToLower(rce.Message), "offline") {
			return DisconnectHostOffline, reason
		}
		return DisconnectRelayUnreachable, reason
	}
	var rae relay.AuthError
	if errors.As(err, &rae) {
		if accessMode == AccessModeCloud {
			return DisconnectCloudAuthExpired, reason
		}
		return DisconnectRelayUnreachable, reason
	}
	switch accessMode {
	case AccessModeSSH, "via":
		return DisconnectSSHUnreachable, reason
	case AccessModeCloud, AccessModeStandaloneRelay:
		return DisconnectRelayUnreachable, reason
	default:
		return DisconnectLANUnreachable, reason
	}
}

func (n *Node) recordRouteLocked(route string, now time.Time, current context.Context) {
	if n.lastRoute == route {
		return
	}
	// A probe or a successful request can verify the fallback. Retire
	// stalled LAN reads, except the request already receiving its response.
	if n.lastRoute == "lan" && route == "relay" {
		n.interruptMobileReadsLocked(current)
	}
	n.lastRoute, n.lastSwitch = route, now
}

func (n *Node) recordProbe(t Target, direct p.Device, directErr error, lanTime time.Duration) {
	st := t.LAN
	accessMode, cloudManaged := n.accessModeFor(t)
	lanOK := directErr == nil && isValidLANDevice(direct, t.Info)
	hintsChanged := false
	if lanOK && st != nil && st.Via == nil && !p.IsSSHAddr(st.LANAddr) && n.lan != nil && direct.Node != nil && len(direct.Node.LANAddrs) > 0 {
		hintsChanged = n.lan.RememberHostAddrs(*st, t.Info.ID, direct.Node.LANAddrs)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	var response *p.HTTPError
	lanRevoked := st != nil && errors.As(directErr, &response) && response.Revoked
	if lanOK {
		route := "lan"
		if st.Via != nil {
			route = "via"
			direct.Node.Name = t.Info.Name
			direct.Node.LANAddrs = nil
		} else if p.IsSSHAddr(st.LANAddr) {
			route = "ssh"
		} else if p.IsRelayAddr(n.lan.ActiveRouteAddress(*st, t.Info.ID)) {
			route = "relay"
		}
		if hintsChanged && route == "relay" {
			n.hintUpgradePending.Store(true)
		}
		n.recordRouteLocked(route, now, nil)
		n.lastSeen = now
		n.status = Status{
			Revoked:        lanRevoked,
			NodeDescriptor: *direct.Node,
			Route:          route,
			RTT:            max(1, lanTime.Milliseconds()),
			AccessMode:     accessMode,
			CloudManaged:   cloudManaged,
			LastRoute:      route,
			LastSeenAt:     now.UTC().Format(time.RFC3339),
		}
		n.status.Online = true
		n.lastProbeFailedAt = time.Time{}
		n.openFailures = 0
		return
	}
	if st != nil && n.lan != nil {
		// One slow or transiently interrupted health check must not invalidate a
		// recently verified Relay. Keep the previous timestamp so consecutive
		// failures cannot extend grace indefinitely.
		if isTransientRelayFailure(directErr) && n.status.Route == "relay" &&
			n.lastProbeFailedAt.IsZero() && now.Sub(n.lastSeen) < 30*time.Second &&
			!n.status.RequireApproval && p.IsRelayAddr(n.lan.ActiveRouteAddress(*st, t.Info.ID)) {
			n.lastProbeFailedAt = now
			return
		}
		n.lastProbeFailedAt = now
	}
	stage, reason := classifyDisconnect(directErr, accessMode)
	if errors.As(directErr, &response) && (response.Status == 401 || response.Status == 403) {
		lastSeenAt := ""
		if !n.lastSeen.IsZero() {
			lastSeenAt = n.lastSeen.UTC().Format(time.RFC3339)
		}
		n.status = Status{
			Denied:           true,
			Revoked:          lanRevoked,
			NodeDescriptor:   p.NodeDescriptor{NodeID: t.Info.ID, Name: t.Info.Name, Platform: t.Info.Platform, PublicKey: t.Info.PublicKey},
			AccessMode:       accessMode,
			CloudManaged:     cloudManaged,
			LastRoute:        n.lastRoute,
			DisconnectStage:  stage,
			DisconnectReason: reason,
			LastSeenAt:       lastSeenAt,
		}
		return
	}
	if n.status.NodeID == "" {
		n.status.NodeDescriptor = p.NodeDescriptor{NodeID: t.Info.ID, PublicKey: t.Info.PublicKey, Name: t.Info.Name, Platform: t.Info.Platform}
		if t.Info.Node != nil {
			n.status.NodeDescriptor = *t.Info.Node
		}
	}
	// Keep the display stable during a short network transition. With no
	// verified route, writes are blocked immediately.
	n.status.Route = ""
	n.status.CanControl = false
	n.status.AccessMode = accessMode
	n.status.CloudManaged = cloudManaged
	n.status.LastRoute = n.lastRoute
	n.status.DisconnectStage = stage
	n.status.DisconnectReason = reason
	if !n.lastSeen.IsZero() {
		n.status.LastSeenAt = n.lastSeen.UTC().Format(time.RFC3339)
	}
	n.status.Online = now.Sub(n.lastSeen) < 12*time.Second
}

func (n *Node) reprobeIfOffline(ctx context.Context) (Target, Status, bool) {
	n.mu.Lock()
	t, status := n.target, n.status
	if status.Route != "" || status.Denied || status.Revoked || t.LAN == nil {
		n.mu.Unlock()
		return t, status, false
	}
	done := n.probingDone
	if done == nil {
		minGap := n.reprobeMinGap
		if minGap <= 0 {
			minGap = defaultOnDemandReprobeMinGap
		}
		if !n.lastProbeFailedAt.IsZero() && time.Since(n.lastProbeFailedAt) < minGap {
			n.mu.Unlock()
			return t, status, false
		}
		done = make(chan struct{})
		n.probingDone = done
		// ProbeHost owns the transport-specific timeout. Each waiter can leave independently.
		go n.probe(context.Background(), done)
	}
	n.mu.Unlock()

	select {
	case <-done:
	case <-ctx.Done():
		return t, status, false
	}
	n.mu.RLock()
	t, status = n.target, n.status
	n.mu.RUnlock()
	return t, status, status.Route != ""
}

func (n *Node) Open(ctx context.Context, method, path string, body []byte, headers http.Header) (*http.Response, error) {
	u, err := url.ParseRequestURI(path)
	if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(u.Path, "/") || strings.ContainsAny(u.Path, "%\\") || strings.Contains(u.Path, "..") {
		return nil, errors.New("invalid peer resource")
	}
	n.mu.RLock()
	t, status := n.target, n.status
	n.mu.RUnlock()
	reprobed := false
	if status.Route == "" {
		var recovered bool
		t, status, recovered = n.reprobeIfOffline(ctx)
		reprobed = true
		if recovered {
			n.notifyRouteChanged()
		}
		if status.Route == "" {
			if status.Revoked {
				return nil, &p.HTTPError{Status: http.StatusForbidden, Message: "device authorization revoked", Revoked: true}
			}
			// A route change can cancel a read while it waits for the shared
			// probe. Preserve cancellation so the caller can use the new route.
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, &p.HTTPError{Status: 503, Message: "target device is offline"}
		}
	}
	if !status.Supports(p.FeaturePeer) {
		return nil, &p.HTTPError{Status: 426, Message: "target device needs a Lever upgrade"}
	}
	if t.LAN == nil {
		return nil, &p.HTTPError{Status: 503, Message: "target device is offline"}
	}
	resp, err := n.lan.OpenPeer(ctx, *t.LAN, t.Info.ID, method, "/peer/v1"+path, body, headers)
	if err != nil {
		activeAddr := n.lan.ActiveRouteAddress(*t.LAN, t.Info.ID)
		if ctx.Err() == nil || (activeAddr == "" && !errors.Is(ctx.Err(), context.Canceled)) {
			n.mu.Lock()
			// On a recently verified Relay route that is still cached in lanclient,
			// tolerate one transient EOF/reset without immediately tearing down the
			// route and Desktop's live SSE stream.
			if n.status.Route == "relay" && p.IsRelayAddr(activeAddr) && isTransientRelayFailure(err) && n.openFailures == 0 && time.Since(n.lastSeen) < 30*time.Second {
				n.openFailures++
			} else {
				n.status.Route = ""
				n.status.CanControl = false
				if reprobed {
					n.lastProbeFailedAt = time.Now()
				} else {
					n.lastProbeFailedAt = time.Time{}
				}
				n.openFailures = 0
			}
			n.mu.Unlock()
		}
		return nil, err
	}
	routeChanged := false
	activeAddr := n.lan.ActiveRouteAddress(*t.LAN, t.Info.ID)
	n.mu.Lock()
	n.openFailures = 0
	if activeAddr != "" && t.LAN.Via == nil {
		nextRoute := "lan"
		if p.IsSSHAddr(activeAddr) {
			nextRoute = "ssh"
		} else if p.IsRelayAddr(activeAddr) {
			nextRoute = "relay"
		}
		if n.status.Route != "" && n.status.Route != nextRoute {
			n.recordRouteLocked(nextRoute, time.Now(), ctx)
			n.status.Route = nextRoute
			n.status.LastRoute = nextRoute
			routeChanged = true
		}
	}
	n.mu.Unlock()
	if routeChanged {
		n.notifyRouteChanged()
	}
	return resp, nil
}

func isTransientRelayFailure(err error) bool {
	if err == nil {
		return false
	}
	var httpErr *p.HTTPError
	if errors.As(err, &httpErr) {
		return false
	}
	var authErr relay.AuthError
	if errors.As(err, &authErr) {
		return false
	}
	var connErr relay.ConnectError
	if errors.As(err, &connErr) {
		return false
	}
	return errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE)
}

// DelegationScope preserves a shared Chat's membership restriction and gives a
// device-only Chat a stable route even when its transport changes.
func (n *Node) DelegationScope(required *model.SharedScope) (model.SharedScope, bool) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if n.target.LAN == nil {
		return model.SharedScope{}, false
	}
	scope := model.SharedScope{HubID: n.target.LAN.Membership.Hub.ID, SpaceID: n.target.LAN.Membership.SpaceID}
	if required == nil || *required == scope {
		return scope, true
	}
	return model.SharedScope{}, false
}
