// Package multinode routes a resource to its owning device. UI requests never
// choose an address and cannot fall through to the local HTTP server.
package multinode

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"lever/internal/lanclient"
	"lever/internal/model"
	p "lever/internal/remoteproto"
)

const (
	defaultOnDemandProbeTimeout  = 8 * time.Second
	defaultOnDemandReprobeMinGap = 1500 * time.Millisecond
)

type Target struct {
	Info p.Device
	LAN  *p.ClientState
}
type Status struct {
	Denied  bool `json:"-"`
	Revoked bool `json:"-"`
	p.NodeDescriptor
	Route string `json:"route"`
	RTT   int64  `json:"rttMs"`
}
type Node struct {
	probeMu              sync.Mutex
	lastRoute            string
	mu                   sync.RWMutex
	target               Target
	lan                  *lanclient.Client
	status               Status
	lastSwitch, lastSeen time.Time
	onDemandProbeTimeout time.Duration
	reprobeMinGap        time.Duration
	onRouteChanged       func()
	probingDone          chan struct{}
	lastProbeFailedAt    time.Time
}

func New(t Target, lan *lanclient.Client) *Node { return &Node{target: t, lan: lan} }
func (n *Node) Update(t Target)                 { n.mu.Lock(); n.target = t; n.mu.Unlock() }
func (n *Node) Status() Status                  { n.mu.RLock(); defer n.mu.RUnlock(); return n.status }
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
	n.probe(ctx, nil)
}

func (n *Node) probe(ctx context.Context, ownedDone chan struct{}) {
	if ownedDone != nil {
		defer func() {
			n.mu.Lock()
			if n.probingDone == ownedDone {
				n.probingDone = nil
			}
			n.mu.Unlock()
			close(ownedDone)
		}()
	}
	n.probeMu.Lock()
	defer n.probeMu.Unlock()
	if ownedDone == nil {
		var localDone chan struct{}
		n.mu.Lock()
		if n.probingDone == nil {
			localDone = make(chan struct{})
			n.probingDone = localDone
		}
		n.mu.Unlock()
		if localDone != nil {
			defer func() {
				n.mu.Lock()
				if n.probingDone == localDone {
					n.probingDone = nil
				}
				n.mu.Unlock()
				close(localDone)
			}()
		}
	}
	n.mu.RLock()
	t := n.target
	n.mu.RUnlock()

	start := time.Now()
	var direct p.Device
	var directErr error
	st := t.LAN
	isSSH := st != nil && p.IsSSHAddr(st.LANAddr)
	tryLAN := st != nil && n.lan != nil
	probeTimeout := 3500 * time.Millisecond
	if isSSH {
		probeTimeout = 15 * time.Second
	}
	if tryLAN {
		probe, cancel := context.WithTimeout(ctx, probeTimeout)
		direct, directErr = n.lan.HostInfo(lanclient.WithIgnoreCooldown(probe), *st, t.Info.ID)
		cancel()
	}
	lanTime := time.Since(start)

	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	lanOK := isValidLANDevice(direct, t.Info)
	var response *p.HTTPError
	lanRevoked := st != nil && errors.As(directErr, &response) && response.Revoked
	if lanOK {
		route := "lan"
		if p.IsSSHAddr(st.LANAddr) {
			route = "ssh"
		} else if p.IsRelayAddr(n.lan.ActiveRouteAddress(*st, t.Info.ID)) {
			route = "relay"
		}
		if n.lastRoute != route {
			n.lastRoute = route
			n.lastSwitch = now
		}
		n.lastSeen = now
		n.status = Status{
			Revoked:        lanRevoked,
			NodeDescriptor: *direct.Node,
			Route:          route,
			RTT:            max(1, lanTime.Milliseconds()),
		}
		n.status.Online = true
		n.lastProbeFailedAt = time.Time{}
		return
	}
	if tryLAN {
		n.lastProbeFailedAt = now
	}
	if errors.As(directErr, &response) && (response.Status == 401 || response.Status == 403) {
		n.status = Status{
			Denied:         true,
			Revoked:        lanRevoked,
			NodeDescriptor: p.NodeDescriptor{NodeID: t.Info.ID, Name: t.Info.Name, Platform: t.Info.Platform, PublicKey: t.Info.PublicKey},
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
		probeTimeout := n.onDemandProbeTimeout
		if probeTimeout <= 0 {
			probeTimeout = defaultOnDemandProbeTimeout
		}
		done = make(chan struct{})
		n.probingDone = done
		go func() {
			probeCtx, cancel := context.WithTimeout(context.Background(), probeTimeout)
			defer cancel()
			n.probe(probeCtx, done)
		}()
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
	if status.Route == "" {
		var recovered bool
		t, status, recovered = n.reprobeIfOffline(ctx)
		if recovered {
			n.notifyRouteChanged()
		}
		if status.Route == "" {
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
	if err != nil && ctx.Err() == nil {
		n.mu.Lock()
		n.status.Route = ""
		n.lastProbeFailedAt = time.Time{}
		n.mu.Unlock()
		return nil, err
	}
	return resp, err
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
