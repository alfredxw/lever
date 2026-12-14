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
	defaultHubLANFastBudget      = 1000 * time.Millisecond
	defaultUpgradeSuccesses      = 2
	defaultUpgradeCooldown       = 30 * time.Second
	defaultHubHealthTimeout      = 10 * time.Second
	defaultHubFailThreshold      = 2
	defaultHubRouteGrace         = 75 * time.Second
	defaultOnDemandProbeTimeout  = 8 * time.Second
	defaultOnDemandReprobeMinGap = 1500 * time.Millisecond
)

type Target struct {
	Info     p.Device
	LAN, Hub *p.ClientState
}
type Status struct {
	Denied  bool `json:"-"`
	Revoked bool `json:"-"`
	p.NodeDescriptor
	Route string `json:"route"`
	RTT   int64  `json:"rttMs"`
}
type Node struct {
	probeMu                        sync.Mutex
	lastRoute                      string
	lanDegraded                    bool
	mu                             sync.RWMutex
	target                         Target
	lan                            *lanclient.Client
	status                         Status
	lastSwitch, lastSeen, lastPing time.Time
	successes                      int
	hubConsecutiveFails            int
	hubLANFastBudget               time.Duration
	upgradeSuccesses               int
	upgradeCooldown                time.Duration
	hubHealthTimeout               time.Duration
	hubFailThreshold               int
	onDemandProbeTimeout           time.Duration
	reprobeMinGap                  time.Duration
	onRouteChanged                 func()
	probingDone                    chan struct{}
	lastProbeFailedAt              time.Time
}

func New(t Target, lan *lanclient.Client) *Node { return &Node{target: t, lan: lan} }
func (n *Node) Update(t Target)                 { n.mu.Lock(); n.target = t; n.mu.Unlock() }
func (n *Node) Status() Status                  { n.mu.RLock(); defer n.mu.RUnlock(); return n.status }
func (n *Node) ResetRouteHysteresis() {
	n.mu.Lock()
	n.lanDegraded = false
	n.hubConsecutiveFails = 0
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

// Probe is called by the single supervisor for this node. Only a verified LAN
// identity can advance the recovery counter. The Hub directory supplies its
// independently authenticated descriptor and presence.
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
	n.probe(ctx, nil, false)
}

func (n *Node) probe(ctx context.Context, ownedDone chan struct{}, onDemand bool) {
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
	lastRoute := n.lastRoute
	lanDegraded := n.lanDegraded
	lastSwitch := n.lastSwitch
	lastPing := n.lastPing
	successes := n.successes
	fastBudget := n.hubLANFastBudget
	upgradeSuccesses := n.upgradeSuccesses
	upgradeCooldown := n.upgradeCooldown
	healthTimeout := n.hubHealthTimeout
	hubFailThreshold := n.hubFailThreshold
	n.mu.RUnlock()
	if fastBudget <= 0 {
		fastBudget = defaultHubLANFastBudget
	}
	if upgradeSuccesses <= 0 {
		upgradeSuccesses = defaultUpgradeSuccesses
	}
	if upgradeCooldown <= 0 {
		upgradeCooldown = defaultUpgradeCooldown
	}
	if healthTimeout <= 0 {
		healthTimeout = defaultHubHealthTimeout
	}
	if hubFailThreshold <= 0 {
		hubFailThreshold = defaultHubFailThreshold
	}
	start := time.Now()
	var direct p.Device
	var directErr error
	st := t.LAN
	if st == nil {
		st = t.Hub
	}
	isSSH := st != nil && p.IsSSHAddr(st.LANAddr)
	tryLAN := st != nil && n.lan != nil && (t.Hub == nil || n.lan.LANAvailable() || isSSH)
	hubDirectoryOnline := t.Hub != nil && t.Info.Online && t.Info.Node != nil && t.Info.Node.Supports(p.FeaturePeer)
	// When a live request triggers on-demand recovery for a currently-offline node,
	// actively verify Hub /health even if the last cached /devices snapshot reported
	// Online=false (e.g. brief Host tunnel reconnect or a prior /devices timeout).
	hubCandidate := hubDirectoryOnline ||
		(onDemand && t.Hub != nil && t.Info.Node != nil && t.Info.Node.Supports(p.FeaturePeer) && t.Info.Node.Supports(p.FeatureHealth))
	needHubPing := hubCandidate && t.Info.Node.Supports(p.FeatureHealth) &&
		(!hubDirectoryOnline || lastRoute != "hub" || t.Info.Node.RequireApproval || time.Since(lastPing) >= 30*time.Second)

	hubOK := hubCandidate
	var hubErr error
	var hubRTT int64
	var lanTime time.Duration

	probeTimeout := 3500 * time.Millisecond
	if isSSH {
		probeTimeout = 15 * time.Second
	}

	switch {
	case !tryLAN && !needHubPing:
		lanTime = time.Since(start)
	case !tryLAN && needHubPing:
		ping, cancel := context.WithTimeout(ctx, healthTimeout)
		timer := time.Now()
		var healthy bool
		hubErr = t.Hub.Do(ping, "GET", t.Hub.SpacePath()+"/nodes/"+url.PathEscape(t.Info.ID)+"/health", nil, &healthy)
		cancel()
		hubOK = hubErr == nil && healthy
		if hubOK {
			hubRTT = max(1, time.Since(timer).Milliseconds())
		}
		lanTime = time.Since(start)
	case tryLAN && !hubCandidate:
		probe, cancel := context.WithTimeout(ctx, probeTimeout)
		direct, directErr = n.lan.HostInfo(lanclient.WithIgnoreCooldown(probe), *st, t.Info.ID)
		cancel()
		lanTime = time.Since(start)
	default:
		// Both LAN probe and Hub route are eligible: race them concurrently
		// (Happy Eyeballs) so foreign Wi-Fi / unreachable LAN never stalls Hub
		// connectivity for 1.5s-3.5s before even starting Hub /health.
		type lanOutcome struct {
			dev     p.Device
			err     error
			elapsed time.Duration
		}
		type hubOutcome struct {
			ok  bool
			rtt int64
			err error
		}

		lanCtx, cancelLAN := context.WithTimeout(ctx, probeTimeout)
		defer cancelLAN()
		lanCallCtx := lanCtx
		if !isSSH {
			lanCallCtx = lanclient.WithDisableRelayFallback(lanCtx)
		}
		lanCh := make(chan lanOutcome, 1)
		go func() {
			d, err := n.lan.HostInfo(lanCallCtx, *st, t.Info.ID)
			lanCh <- lanOutcome{dev: d, err: err, elapsed: time.Since(start)}
		}()

		waitLANBounded := func(limit time.Duration) {
			if isSSH {
				select {
				case res := <-lanCh:
					direct, directErr, lanTime = res.dev, res.err, res.elapsed
				case <-ctx.Done():
					cancelLAN()
				}
				return
			}
			if limit <= 0 {
				select {
				case res := <-lanCh:
					direct, directErr, lanTime = res.dev, res.err, res.elapsed
				default:
					cancelLAN()
					n.lan.RecordMiss(*st, t.Info.ID)
					lanTime = time.Since(start)
				}
				return
			}
			grace := time.NewTimer(limit)
			defer grace.Stop()
			select {
			case res := <-lanCh:
				direct, directErr, lanTime = res.dev, res.err, res.elapsed
			case <-grace.C:
				cancelLAN()
				n.lan.RecordMiss(*st, t.Info.ID)
				lanTime = time.Since(start)
			case <-ctx.Done():
				cancelLAN()
				lanTime = time.Since(start)
			}
		}

		if !needHubPing {
			waitLANBounded(fastBudget)
		} else {
			hubCtx, cancelHub := context.WithTimeout(ctx, healthTimeout)
			defer cancelHub()
			hubCh := make(chan hubOutcome, 1)
			go func() {
				timer := time.Now()
				var healthy bool
				err := t.Hub.Do(hubCtx, "GET", t.Hub.SpacePath()+"/nodes/"+url.PathEscape(t.Info.ID)+"/health", nil, &healthy)
				var rtt int64
				if err == nil && healthy {
					rtt = max(1, time.Since(timer).Milliseconds())
				}
				hubCh <- hubOutcome{ok: err == nil && healthy, rtt: rtt, err: err}
			}()

			needUpgradeHysteresis := lastRoute == "hub" && lanDegraded
			lanCanWinImmediately := !needUpgradeHysteresis || (successes+1 >= upgradeSuccesses && time.Since(lastSwitch) >= upgradeCooldown)
			select {
			case res := <-lanCh:
				direct, directErr, lanTime = res.dev, res.err, res.elapsed
				if isValidLANDevice(direct, t.Info) && lanCanWinImmediately {
					cancelHub()
					hubOK = false
				} else {
					select {
					case hres := <-hubCh:
						hubOK = hres.ok
						hubRTT = hres.rtt
						hubErr = hres.err
					case <-ctx.Done():
						cancelHub()
						hubOK = false
					}
				}
			case hres := <-hubCh:
				hubOK = hres.ok
				hubRTT = hres.rtt
				hubErr = hres.err
				if hubOK {
					waitLANBounded(fastBudget - time.Since(start))
				} else {
					select {
					case res := <-lanCh:
						direct, directErr, lanTime = res.dev, res.err, res.elapsed
					case <-ctx.Done():
						cancelLAN()
						lanTime = time.Since(start)
					}
				}
			case <-ctx.Done():
				cancelLAN()
				cancelHub()
				hubOK = false
				lanTime = time.Since(start)
			}
			// If Hub /health failed while the initial LAN attempt exited early due to
			// a prior Hub-online cooldown, retry once ignoring cooldown so same-LAN
			// hosts can rescue immediately instead of waiting for cooldown expiry.
			if !hubOK && !isValidLANDevice(direct, t.Info) && ctx.Err() == nil && !isSSH &&
				errors.Is(directErr, lanclient.ErrDiscoveryCoolingDown) {
				rescueCtx, rescueCancel := context.WithTimeout(ctx, probeTimeout)
				direct, directErr = n.lan.HostInfo(lanclient.WithIgnoreCooldown(rescueCtx), *st, t.Info.ID)
				rescueCancel()
				lanTime = time.Since(start)
			}
		}
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	lanOK := isValidLANDevice(direct, t.Info)
	if lanOK {
		n.successes++
	} else {
		n.successes = 0
	}
	var hubHTTPErr *p.HTTPError
	hubTransientFailure := needHubPing && !hubOK && hubErr != nil && !errors.As(hubErr, &hubHTTPErr) && ctx.Err() == nil
	if hubOK {
		n.hubConsecutiveFails = 0
	} else if hubTransientFailure {
		n.hubConsecutiveFails++
	} else {
		n.hubConsecutiveFails = 0
	}
	// Hold an already-established Hub route across a single transient /health
	// timeout when Hub still reports the device online, so brief overseas/proxy
	// jitter does not tear down SSE streams or return 503. Definitive HTTP
	// errors (e.g. 503 offline, 401/403) and approval-gated hosts still drop
	// immediately.
	holdHubRoute := !lanOK &&
		hubTransientFailure &&
		hubDirectoryOnline &&
		n.lastRoute == "hub" &&
		n.status.Route == "hub" &&
		!t.Info.Node.RequireApproval &&
		n.hubConsecutiveFails < hubFailThreshold &&
		now.Sub(n.lastSeen) < defaultHubRouteGrace
	route := ""
	directRoute := "lan"
	if st != nil && p.IsSSHAddr(st.LANAddr) {
		directRoute = "ssh"
	} else if st != nil && p.IsRelayAddr(n.lan.ActiveRouteAddress(*st, t.Info.ID)) {
		directRoute = "relay"
	}
	var descriptor *p.NodeDescriptor
	needHysteresis := n.lastRoute == "hub" && n.lanDegraded
	canUseLAN := !needHysteresis || !hubOK || (n.successes >= upgradeSuccesses && now.Sub(n.lastSwitch) >= upgradeCooldown)
	if lanOK && canUseLAN {
		route = directRoute
		descriptor = direct.Node
		n.hubConsecutiveFails = 0
	} else if hubOK {
		route = "hub"
		descCopy := *t.Info.Node
		descCopy.Online = true
		descriptor = &descCopy
		if onDemand && !t.Info.Online && n.target.Info.ID == t.Info.ID {
			n.target.Info.Online = true
			if n.target.Info.Node != nil {
				nodeCopy := *n.target.Info.Node
				nodeCopy.Online = true
				n.target.Info.Node = &nodeCopy
			}
		}
	} else if holdHubRoute {
		route = "hub"
		descriptor = t.Info.Node
	}
	var response *p.HTTPError
	lanRevoked := t.LAN != nil && errors.As(directErr, &response) && response.Revoked
	if route != "" {
		if n.lastRoute != route {
			if n.lastRoute == "lan" && route == "hub" {
				n.lanDegraded = true
			} else if route == "lan" {
				n.lanDegraded = false
			}
			n.lastRoute = route
			n.lastSwitch = now
		}
		if !holdHubRoute {
			n.lastSeen = now
		}
		if hubRTT > 0 {
			n.lastPing = now
		} else if route == "hub" && n.status.Route == "hub" {
			hubRTT = n.status.RTT
		}
		n.status = Status{Revoked: lanRevoked, NodeDescriptor: *descriptor, Route: route, RTT: hubRTT}
		if route == "lan" || route == "ssh" || route == "relay" {
			n.status.RTT = max(1, lanTime.Milliseconds())
		}
		n.status.Online = true
		n.lastProbeFailedAt = time.Time{}
		return
	}
	if tryLAN || needHubPing {
		n.lastProbeFailedAt = now
	}
	if errors.As(directErr, &response) && (response.Status == 401 || response.Status == 403) {
		n.status = Status{Denied: true, Revoked: lanRevoked, NodeDescriptor: p.NodeDescriptor{NodeID: t.Info.ID, Name: t.Info.Name, Platform: t.Info.Platform, PublicKey: t.Info.PublicKey}}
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
	if status.Route != "" || status.Denied || status.Revoked || (t.LAN == nil && t.Hub == nil) {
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
			n.probe(probeCtx, done, true)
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
	cameFromLAN := false
	if status.Route == "lan" || status.Route == "ssh" || status.Route == "relay" {
		cameFromLAN = true
		st := t.LAN
		if st == nil {
			st = t.Hub
		}
		if st != nil {
			resp, err := n.lan.OpenPeer(ctx, *st, t.Info.ID, method, "/peer/v1"+path, body, headers)
			if err == nil || ctx.Err() != nil {
				return resp, err
			}
			if t.Hub == nil || !t.Info.Online || t.Info.Node == nil || !t.Info.Node.Supports(p.FeaturePeer) {
				n.mu.Lock()
				n.status.Route = ""
				n.successes = 0
				n.lastProbeFailedAt = time.Time{}
				n.mu.Unlock()
				return nil, err
			}
			n.mu.Lock()
			if n.status.Route == "lan" || n.lastRoute == "lan" {
				n.lanDegraded = true
			}
			n.status.Route = "hub"
			n.lastRoute = "hub"
			n.lastSwitch = time.Now()
			n.successes = 0
			n.mu.Unlock()
			n.notifyRouteChanged()
			if method != http.MethodGet || headers.Get("Upgrade") != "" {
				return nil, err
			}
		}
	} else if status.Route != "hub" {
		return nil, &p.HTTPError{Status: 503, Message: "target device is offline"}
	}
	if t.Hub == nil {
		return nil, &p.HTTPError{Status: 503, Message: "target device is offline"}
	}
	req, err := t.Hub.Request(ctx, method, t.Hub.SpacePath()+"/nodes/"+url.PathEscape(t.Info.ID)+path, body)
	if err != nil {
		return nil, err
	}
	p.CopyPeerRequest(req.Header, headers, u.Path)
	var resp *http.Response
	if req.Header.Get("Upgrade") != "" {
		resp, err = t.Hub.HTTP1StreamingClient().Do(req)
	} else {
		resp, err = t.Hub.StreamingClient().Do(req)
	}
	// If Hub failed or returned 503 (e.g. Host's Hub tunnel briefly disconnected)
	// on an idempotent GET, transparently fail over to LAN when on the same Wi-Fi.
	if !cameFromLAN && method == http.MethodGet && headers.Get("Upgrade") == "" && ctx.Err() == nil &&
		((err != nil) || (resp != nil && resp.StatusCode == http.StatusServiceUnavailable)) {
		st := t.LAN
		if st == nil {
			st = t.Hub
		}
		if st != nil && n.lan != nil && (n.lan.LANAvailable() || p.IsSSHAddr(st.LANAddr)) {
			lanResp, lanErr := n.lan.OpenPeer(lanclient.WithIgnoreCooldown(ctx), *st, t.Info.ID, method, "/peer/v1"+path, body, headers)
			if lanErr == nil && lanResp != nil && lanResp.StatusCode < http.StatusInternalServerError &&
				lanResp.StatusCode != http.StatusUnauthorized && lanResp.StatusCode != http.StatusForbidden {
				if resp != nil {
					_ = resp.Body.Close()
				}
				directRoute := "lan"
				if p.IsSSHAddr(st.LANAddr) {
					directRoute = "ssh"
				} else if p.IsRelayAddr(n.lan.ActiveRouteAddress(*st, t.Info.ID)) {
					directRoute = "relay"
				}
				now := time.Now()
				n.mu.Lock()
				n.status.Route = directRoute
				n.status.Online = true
				n.lastRoute = directRoute
				n.lastSwitch = now
				n.lastSeen = now
				n.lanDegraded = false
				n.hubConsecutiveFails = 0
				n.lastProbeFailedAt = time.Time{}
				n.mu.Unlock()
				n.notifyRouteChanged()
				return lanResp, nil
			}
			if lanResp != nil {
				_ = lanResp.Body.Close()
			}
		}
	}
	return resp, err
}

// DelegationScope preserves a shared Chat's membership restriction and gives a
// device-only Chat a stable route even when its transport changes.
func (n *Node) DelegationScope(required *model.SharedScope) (model.SharedScope, bool) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	for _, st := range []*p.ClientState{n.target.Hub, n.target.LAN} {
		if st == nil {
			continue
		}
		scope := model.SharedScope{HubID: st.Membership.Hub.ID, SpaceID: st.Membership.SpaceID}
		if required == nil || *required == scope {
			return scope, true
		}
	}
	return model.SharedScope{}, false
}
