package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"lever/internal/eventstream"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lever/internal/model"
	"lever/internal/multinode"
	"lever/internal/realtime"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

var (
	nodeHubPollInterval       = 6 * time.Second
	nodeHubDirectoryTimeout   = 10 * time.Second
	nodeHubDirectoryMaxFails  = 2
	nodeOnlineProbeInterval   = 4 * time.Second
	nodeOfflineBackoffInitial = 4 * time.Second
	nodeOfflineBackoffMax     = 60 * time.Second
)

type connectedNode struct {
	router        *multinode.Node
	cancel        context.CancelFunc
	view          NodeOverview
	customName    string
	lastHubOnline bool
	lastLANAddr   string
	watchWake     chan struct{}
	probeDirty    atomic.Bool
}

func (n *connectedNode) wakeWatch() {
	n.probeDirty.Store(true)
	n.pokeWatch()
}

func (n *connectedNode) pokeWatch() {
	if n.watchWake == nil {
		return
	}
	select {
	case n.watchWake <- struct{}{}:
	default:
	}
}
type NodeView struct {
	NodeOverview
	Route string `json:"route,omitempty"`
	RTT   int64  `json:"rttMs,omitempty"`
}

func (h *Host) directPeers(ctx context.Context) ([]p.ClientState, error) {
	return store.List[p.ClientState](ctx, h.App.Store.ReadDB(), `SELECT json_object('membership',json(membership),'directGrant',grant,'lanAddr',address,'hostName',name,'hostPlatform',platform,'direct',json('true')) FROM remote_peers ORDER BY node_id`)
}

func (h *Host) directPeerLookup(ctx context.Context) ([]byte, []p.ClientState, error) {
	var key []byte
	if err := h.App.Store.ReadDB().QueryRowContext(ctx, "SELECT key FROM remote_identity").Scan(&key); err != nil {
		return nil, nil, err
	}
	peers, err := h.directPeers(ctx)
	return key, peers, err
}

func (h *Host) pruneRevokedHubControllers(ctx context.Context, scope model.SharedScope, devices []p.Device) {
	var revoked []string
	for _, d := range devices {
		if d.Revoked && d.ID != "" && d.ID != h.App.Store.DeviceID {
			revoked = append(revoked, d.ID)
		}
	}
	if len(revoked) == 0 {
		return
	}
	var toDelete []string
	for _, id := range revoked {
		var exists bool
		err := h.App.Store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM remote_trusted_controllers WHERE hub=?1 AND space=?2 AND controller=?3)
			OR EXISTS(SELECT 1 FROM remote_pending_controllers WHERE hub=?1 AND space=?2 AND controller=?3)`,
			scope.HubID, scope.SpaceID, id).Scan(&exists)
		if err == nil && exists {
			toDelete = append(toDelete, id)
		}
	}
	if len(toDelete) == 0 {
		return
	}
	if err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, id := range toDelete {
			if _, err := tx.Exec("DELETE FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=?", scope.HubID, scope.SpaceID, id); err != nil {
				return err
			}
			if _, err := tx.Exec("DELETE FROM remote_pending_controllers WHERE hub=? AND space=? AND controller=?", scope.HubID, scope.SpaceID, id); err != nil {
				return err
			}
		}
		return nil
	}); err == nil {
		for _, id := range toDelete {
			h.disconnectPeerRealtime(scope.HubID, scope.SpaceID, id)
			h.notifyHubPolicy(scope, id)
		}
	}
}

func (h *Host) forgetRevokedDirectPeer(ctx context.Context, nodeID string, pub []byte) {
	if nodeID == "" || len(pub) == 0 {
		return
	}
	if _, peers, err := h.directPeerLookup(ctx); err == nil {
		for _, peer := range peers {
			if peer.Membership.Hub.ID == nodeID && bytes.Equal(peer.Membership.Hub.PublicKey, pub) {
				h.lanClient.Forget(peer)
				break
			}
		}
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	_ = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM remote_peers WHERE node_id=? AND json_extract(membership,'$.hub.publicKey')=?", nodeID, pubB64); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=? AND pub=?", h.App.Store.DeviceID, h.App.Store.DeviceID, nodeID, pub); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM remote_pending_controllers WHERE hub=? AND space=? AND controller=? AND pub=?", h.App.Store.DeviceID, h.App.Store.DeviceID, nodeID, pub)
		return err
	})
	h.nodesMu.Lock()
	if n := h.nodes[nodeID]; n != nil {
		n.cancel()
		delete(h.nodes, nodeID)
	}
	h.nodesMu.Unlock()
	h.reload()
}

func (h *Host) wakeNode(nodeID string) {
	if nodeID == "" {
		return
	}
	h.nodesMu.RLock()
	n := h.nodes[nodeID]
	h.nodesMu.RUnlock()
	if n != nil {
		n.wakeWatch()
	}
}

func (h *Host) pollNodes() {
	defer h.wg.Done()
	for {
		hasHubDirectory, ok := h.refreshNodes(h.ctx)
		if !hasHubDirectory && ok {
			select {
			case <-h.ctx.Done():
				return
			case <-h.nodesChanged:
			}
			continue
		}
		timer := time.NewTimer(nodeHubPollInterval)
		select {
		case <-h.ctx.Done():
			timer.Stop()
			return
		case <-h.nodesChanged:
			timer.Stop()
		case <-timer.C:
		}
	}
}
func (h *Host) refreshNodes(ctx context.Context) (bool, bool) {
	targets := map[string]multinode.Target{}
	var key []byte
	if err := h.App.Store.ReadDB().QueryRowContext(ctx, "SELECT key FROM remote_identity").Scan(&key); err != nil || len(key) != ed25519.PrivateKeySize {
		return false, false
	}
	sshChanged := map[string]bool{}
	if h.sshPool != nil {
		if sshConfigs, serr := h.sshPeerConfigs(ctx); serr == nil {
			for _, id := range h.sshPool.SyncConfigs(sshConfigs) {
				sshChanged[id] = true
			}
		}
	}
	direct, err := h.directPeers(ctx)
	if err != nil {
		return false, false
	}
	customNames := map[string]string{}
	for _, st := range direct {
		st.Key = key
		id := st.Membership.Hub.ID
		if p.IsSSHAddr(st.LANAddr) && strings.TrimSpace(st.HostName) != "" {
			customNames[id] = strings.TrimSpace(st.HostName)
		}
		targets[id] = multinode.Target{Info: p.Device{Identity: st.Membership.Hub, Name: st.HostName, Platform: st.HostPlatform}, LAN: &st}
	}
	bindings, err := h.bindings(ctx, false)
	if err != nil {
		return false, false
	}
	h.nodesMu.RLock()
	previous := h.hubDirectories
	prevFails := h.hubDirectoryFails
	h.nodesMu.RUnlock()
	next := map[model.SharedScope][]p.Device{}
	nextFails := map[model.SharedScope]int{}
	hasHubDirectory := false
	type hubDirFetch struct {
		scope   model.SharedScope
		st      p.ClientState
		devices []p.Device
		fails   int
		skip    bool
	}
	var hubBindings []Binding
	for _, b := range bindings {
		if b.Direct || !b.Role.Controls() {
			continue
		}
		hasHubDirectory = true
		hubBindings = append(hubBindings, b)
	}
	fetched := make([]hubDirFetch, len(hubBindings))
	var dirWG sync.WaitGroup
	for idx, b := range hubBindings {
		dirWG.Add(1)
		go func(i int, b Binding) {
			defer dirWG.Done()
			st, err := stateFor(ctx, h.App.Store, b.SharedScope)
			if err != nil {
				fetched[i].skip = true
				return
			}
			probe, cancel := context.WithTimeout(ctx, nodeHubDirectoryTimeout)
			var entries []struct {
				p.Device
				LANProof string `json:"lanProof"`
			}
			err = st.Do(probe, "GET", st.SpacePath()+"/devices?lan=1", nil, &entries)
			cancel()
			var devices []p.Device
			var fails int
			if err == nil {
				devices = make([]p.Device, 0, len(entries))
				for _, item := range entries {
					if item.LANProof != "" {
						h.lanClient.RememberHost(st, item.ID, item.LANProof)
					}
					if item.Node != nil {
						h.lanClient.RememberHostAddrs(st, item.ID, item.Node.LANAddrs)
					}
					devices = append(devices, item.Device)
				}
				h.pruneRevokedHubControllers(ctx, b.SharedScope, devices)
			} else {
				var he *p.HTTPError
				if errors.As(err, &he) && (he.Status == 401 || he.Status == 403) {
					fetched[i].skip = true
					return
				}
				fails = prevFails[b.SharedScope] + 1
				if ctx.Err() == nil {
					slog.Warn("hub directory poll failed", "origin", st.Origin, "hub", b.HubID, "attempt", fails, "maxAttempts", nodeHubDirectoryMaxFails, "error", err)
				}
				devices = slices.Clone(previous[b.SharedScope])
				if fails >= nodeHubDirectoryMaxFails {
					for j := range devices {
						devices[j].Online = false
					}
				}
			}
			fetched[i] = hubDirFetch{scope: b.SharedScope, st: st, devices: devices, fails: fails}
		}(idx, b)
	}
	dirWG.Wait()
	for i := range fetched {
		if fetched[i].skip {
			continue
		}
		st := fetched[i].st
		devices := fetched[i].devices
		next[fetched[i].scope] = devices
		if fetched[i].fails > 0 {
			nextFails[fetched[i].scope] = fetched[i].fails
		}
		for _, d := range devices {
			if d.Revoked || !d.Role.Executes() || d.ID == h.App.Store.DeviceID {
				continue
			}
			t := targets[d.ID]
			if t.Info.ID != "" && !bytes.Equal(t.Info.PublicKey, d.PublicKey) {
				continue
			}
			t.Info = d
			t.Hub = &st
			targets[d.ID] = t
		}
	}
	h.nodesMu.Lock()
	defer h.nodesMu.Unlock()
	h.hubDirectories = next
	h.hubDirectoryFails = nextFails
	for id, n := range h.nodes {
		if _, ok := targets[id]; !ok {
			n.cancel()
			delete(h.nodes, id)
		}
	}
	for id, t := range targets {
		lanAddr := ""
		if t.LAN != nil {
			lanAddr = t.LAN.LANAddr
		}
		if n := h.nodes[id]; n != nil {
			shouldWake := sshChanged[id] || (!n.lastHubOnline && t.Info.Online) || n.lastLANAddr != lanAddr
			n.lastHubOnline = t.Info.Online
			n.lastLANAddr = lanAddr
			n.customName = customNames[id]
			n.router.Update(t)
			if shouldWake {
				n.wakeWatch()
			}
			continue
		}
		child, cancel := context.WithCancel(ctx)
		n := &connectedNode{
			router:        multinode.New(t, &h.lanClient),
			cancel:        cancel,
			customName:    customNames[id],
			lastHubOnline: t.Info.Online,
			lastLANAddr:   lanAddr,
			watchWake:     make(chan struct{}, 1),
		}
		h.nodes[id] = n
		h.wg.Add(1)
		go h.followNode(child, n)
	}
	return hasHubDirectory, true
}
func (h *Host) followNode(ctx context.Context, n *connectedNode) {
	defer h.wg.Done()
	var watched string
	var stop context.CancelFunc
	var watchDone chan struct{}
	stopCurrentWatch := func() {
		if stop != nil {
			stop()
			<-watchDone
			stop = nil
			watchDone = nil
		}
	}
	defer stopCurrentWatch()
	var previousRoute string
	var loggedRoute string
	var previousLevel p.AccessLevel
	var overviewDirty atomic.Bool
	overviewDirty.Store(true)
	var lastOverviewAt time.Time
	var lastProbeAt time.Time
	var watchCursorMu sync.Mutex
	var watchCursor int64
	var watchEpoch string
	var offlineBackoff time.Duration
	const minOverviewRefreshGap = 500 * time.Millisecond
	n.probeDirty.Store(true)
	for ctx.Err() == nil {
		status := n.router.Status()
		watchAlive := watchDone != nil && !closed(watchDone)
		needProbe := lastProbeAt.IsZero() ||
			n.probeDirty.Swap(false) ||
			!status.Online ||
			status.Route == "" ||
			status.Denied ||
			!watchAlive ||
			time.Since(lastProbeAt) >= nodeOnlineProbeInterval
		if needProbe {
			n.router.Probe(ctx)
			lastProbeAt = time.Now()
			status = n.router.Status()
			if status.Route != loggedRoute && ctx.Err() == nil {
				if loggedRoute != "" && status.Route == "" {
					slog.Warn("remote node route lost", "node", status.NodeID, "name", status.Name, "prevRoute", loggedRoute, "online", status.Online, "denied", status.Denied)
				} else if status.Route != "" {
					slog.Info("remote node route active", "node", status.NodeID, "name", status.Name, "route", status.Route, "prevRoute", loggedRoute, "rttMs", status.RTT)
				}
				loggedRoute = status.Route
			}
		}
		if status.Revoked {
			h.forgetRevokedDirectPeer(ctx, status.NodeID, status.PublicKey)
			return
		}
		if status.Denied {
			h.nodesMu.Lock()
			n.view = NodeOverview{}
			h.nodesMu.Unlock()
			previousRoute = ""
			previousLevel = ""
			overviewDirty.Store(true)
			watchCursorMu.Lock()
			watchCursor, watchEpoch = 0, ""
			watchCursorMu.Unlock()
		} else if status.Route == "" {
			previousRoute = ""
			overviewDirty.Store(true)
		}
		routeOrLevelChanged := previousRoute != status.Route || previousLevel != status.AccessLevel
		wantOverview := !status.Denied && status.Route != "" && (routeOrLevelChanged || overviewDirty.Load())
		var overviewCooldown time.Duration
		if wantOverview && !routeOrLevelChanged && !lastOverviewAt.IsZero() {
			if gap := minOverviewRefreshGap - time.Since(lastOverviewAt); gap > 0 {
				wantOverview = false
				overviewCooldown = gap
			}
		}
		if wantOverview {
			timeout, cancel := context.WithTimeout(ctx, 5*time.Second)
			resp, err := n.router.Open(timeout, "GET", "/overview?requests=1&runs=1", nil, nil)
			var view NodeOverview
			discard := false
			if err == nil {
				if resp.StatusCode == 200 {
					err = json.NewDecoder(resp.Body).Decode(&view)
				} else {
					discard = resp.StatusCode == 401 || resp.StatusCode == 403
					err = errors.New(resp.Status)
				}
				resp.Body.Close()
			}
			cancel()
			lastOverviewAt = time.Now()
			h.nodesMu.Lock()
			if discard {
				n.view = NodeOverview{}
				overviewDirty.Store(true)
				n.probeDirty.Store(true)
			} else if err == nil && view.Node.NodeID == status.NodeID && bytes.Equal(view.Node.PublicKey, status.PublicKey) {
				view.TagResources()
				n.view = view
				previousRoute, previousLevel = status.Route, status.AccessLevel
				overviewDirty.Store(false)
				watchCursorMu.Lock()
				if watchCursor == 0 {
					watchCursor = view.Cursor
					if view.SyncCursor != nil {
						watchEpoch = view.SyncCursor.Epoch
						if view.SyncCursor.Sequence > watchCursor {
							watchCursor = view.SyncCursor.Sequence
						}
					}
				}
				watchCursorMu.Unlock()
			} else if err != nil {
				n.probeDirty.Store(true)
			}
			h.nodesMu.Unlock()
		}
		wantRoute := status.Route
		if watched != wantRoute || (watchDone != nil && closed(watchDone)) {
			stopCurrentWatch()
			watched = wantRoute
			if watched != "" {
				child, cancel := context.WithCancel(ctx)
				stop = cancel
				watchDone = make(chan struct{})
				watchCursorMu.Lock()
				cursor, cursorEpoch := watchCursor, watchEpoch
				watchCursorMu.Unlock()
				if cursor == 0 {
					h.nodesMu.RLock()
					cursor = n.view.Cursor
					if n.view.SyncCursor != nil {
						cursorEpoch = n.view.SyncCursor.Epoch
						if n.view.SyncCursor.Sequence > cursor {
							cursor = n.view.SyncCursor.Sequence
						}
					}
					h.nodesMu.RUnlock()
				}
				nodeID := status.NodeID
				go func(done chan struct{}, after int64, ep string) {
					defer cancel()
					defer close(done)
					q := "scope=all&live=1&toolOutput=lazy&after=" + strconv.FormatInt(after, 10)
					if ep != "" {
						q += "&epoch=" + ep
					}
					resp, err := n.router.Open(child, "GET", "/events?"+q, nil, nil)
					if err != nil {
						return
					}
					defer resp.Body.Close()
					if resp.StatusCode == 200 {
						_ = eventstream.Consume(child, resp.Body, func(rec eventstream.Record) error {
							h.App.RemoteNodeChanged()
							if rec.Type == "reset" {
								watchCursorMu.Lock()
								watchCursor, watchEpoch = 0, ""
								watchCursorMu.Unlock()
								overviewDirty.Store(true)
								n.pokeWatch()
								if broker := h.getLocalRealtimeBroker(); broker != nil && nodeID != "" {
									realtime.RouteRemoteEvent(broker, nodeID, model.Event{Type: "reset", NodeID: nodeID})
								}
								return child.Err()
							}
							if len(rec.Data) > 0 {
								var ev model.Event
								if json.Unmarshal(rec.Data, &ev) == nil {
									if rec.Type == "run-progress" && ev.Type == "" {
										ev.Type = "run-progress"
									}
									if ev.Sequence > 0 {
										watchCursorMu.Lock()
										if ev.Epoch != "" && ev.Epoch != watchEpoch {
											watchEpoch = ev.Epoch
											watchCursor = ev.Sequence
										} else if ev.Sequence > watchCursor {
											watchCursor = ev.Sequence
										}
										watchCursorMu.Unlock()
									}
									if rec.Type != "run-progress" && ev.Type != "run-progress" && ev.Type != "provider-usage" {
										overviewDirty.Store(true)
										n.pokeWatch()
									}
									if broker := h.getLocalRealtimeBroker(); broker != nil && nodeID != "" {
										realtime.RouteRemoteEvent(broker, nodeID, ev)
									}
								}
							}
							return child.Err()
						})
					}
				}(watchDone, cursor, cursorEpoch)
			}
		}
		wait := nodeOnlineProbeInterval
		if status.Online && status.Route != "" && !status.Denied {
			offlineBackoff = 0
			if overviewCooldown > 0 && overviewCooldown < wait {
				wait = overviewCooldown
			}
		} else {
			if offlineBackoff <= 0 {
				offlineBackoff = nodeOfflineBackoffInitial
			} else {
				offlineBackoff = min(offlineBackoff*2, nodeOfflineBackoffMax)
			}
			wait = offlineBackoff
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-n.watchWake:
			timer.Stop()
			offlineBackoff = 0
		case <-timer.C:
		}
	}
}
func closed(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}
func (h *Host) NodeStatus() []multinode.Status {
	h.nodesMu.RLock()
	defer h.nodesMu.RUnlock()
	status := make([]multinode.Status, 0, len(h.nodes))
	for _, node := range h.nodes {
		status = append(status, node.router.Status())
	}
	slices.SortFunc(status, func(a, b multinode.Status) int { return strings.Compare(a.NodeID, b.NodeID) })
	return status
}

func (h *Host) Nodes() []NodeView {
	h.nodesMu.RLock()
	defer h.nodesMu.RUnlock()
	out := make([]NodeView, 0, len(h.nodes))
	for _, n := range h.nodes {
		status := n.router.Status()
		if status.NodeID == "" {
			continue
		}
		v := n.view
		v.Node = status.NodeDescriptor
		if n.customName != "" {
			v.Node.Name = n.customName
		}
		if !v.Node.Online {
			v.Requests = nil
		}
		out = append(out, NodeView{NodeOverview: v, Route: status.Route, RTT: status.RTT})
	}
	slices.SortFunc(out, func(a, b NodeView) int { return strings.Compare(a.Node.NodeID, b.Node.NodeID) })
	return out
}
func (h *Host) RouteNode(w http.ResponseWriter, r *http.Request) {
	h.RouteNodeWithOptions(w, r, p.PeerProxyOptions{})
}

func (h *Host) RouteNodeWithOptions(w http.ResponseWriter, r *http.Request, opts p.PeerProxyOptions) {
	h.nodesMu.RLock()
	n := h.nodes[r.PathValue("node")]
	h.nodesMu.RUnlock()
	if n == nil {
		http.NotFound(w, r)
		return
	}
	path := "/" + r.PathValue("route")
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 24<<20))
	if err != nil {
		http.Error(w, "request too large", 413)
		return
	}
	nodeID := r.PathValue("node")
	p.ProxyPeerWithOptions(w, r, r.PathValue("route"), func(out *http.Request) (*http.Response, error) {
		resp, err := n.router.Open(out.Context(), out.Method, path, body, out.Header)
		if err != nil && h.relayCloud != nil {
			var he *p.HTTPError
			if !errors.As(err, &he) || he.Status >= 500 {
				var targetPub []byte
				if st, ok := n.router.DirectState(); ok {
					targetPub = st.Membership.Hub.PublicKey
				} else {
					targetPub = n.router.Status().PublicKey
				}
				if h.relayCloud.tryEnqueueOfflineDropbox(out.Context(), nodeID, targetPub, out.Method, path, body) {
					hdr := make(http.Header)
					hdr.Set("Content-Type", "application/json")
					hdr.Set("X-Lever-Dropbox-Queued", "1")
					return &http.Response{
						StatusCode: http.StatusAccepted,
						Status:     "202 Accepted",
						Header:     hdr,
						Body:       io.NopCloser(strings.NewReader(`{"queued":true,"via":"dropbox"}`)),
					}, nil
				}
			}
		}
		return resp, err
	}, opts)
}

func (h *Host) ServeIsolatedNodePreview(w http.ResponseWriter, r *http.Request, nodeID, route string, cfg p.IsolatedPreviewConfig) {
	h.nodesMu.RLock()
	n := h.nodes[nodeID]
	h.nodesMu.RUnlock()
	if n == nil {
		http.NotFound(w, r)
		return
	}
	escaped := (&url.URL{Path: "/" + route}).EscapedPath()
	p.ServeIsolatedPeerPreview(w, r, route, cfg, func(out *http.Request) (*http.Response, error) {
		return n.router.Open(out.Context(), out.Method, escaped, nil, out.Header)
	})
}
