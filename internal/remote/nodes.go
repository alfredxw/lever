package remote

import (
	"bytes"
	"context"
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
	nodeOnlineProbeInterval   = 4 * time.Second
	nodeOfflineBackoffInitial = 4 * time.Second
	nodeOfflineBackoffMax     = 60 * time.Second
	sshDirectRescueInterval   = 30 * time.Second
)

type connectedNode struct {
	router              *multinode.Node
	cancel              context.CancelFunc
	view                NodeOverview
	customName          string
	sshHost             string
	lastLANAddr         string
	lastSyncedAt        time.Time
	watchWake           chan struct{}
	probeDirty          atomic.Bool
	directRescueDirty   atomic.Bool
	directRescueRunning atomic.Bool
}

func (n *connectedNode) wakeWatch() {
	n.probeDirty.Store(true)
	n.directRescueDirty.Store(true)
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
	Route            string `json:"route,omitempty"`
	RTT              int64  `json:"rttMs,omitempty"`
	AccessMode       string `json:"accessMode,omitempty"`
	CloudManaged     bool   `json:"cloudManaged,omitempty"`
	LastRoute        string `json:"lastRoute,omitempty"`
	DisconnectStage  string `json:"disconnectStage,omitempty"`
	DisconnectReason string `json:"disconnectReason,omitempty"`
	LastSeenAt       string `json:"lastSeenAt,omitempty"`
	LastSyncedAt     string `json:"lastSyncedAt,omitempty"`
	SSHHost          string `json:"sshHost,omitempty"`
	CanWakeSSH       bool   `json:"canWakeSsh,omitempty"`
}

func (h *Host) directPeers(ctx context.Context) ([]p.ClientState, error) {
	peers, err := store.List[p.ClientState](ctx, h.App.Store.ReadDB(), `SELECT json_object('membership',json(membership),'directGrant',grant,'lanAddr',address,'hostName',name,'hostPlatform',platform,'direct',json('true')) FROM remote_peers ORDER BY node_id`)
	if err != nil {
		return nil, err
	}
	if h.relayCloud != nil {
		cfg := h.relayCloud.loadCloudConfig(ctx)
		if cfg.Enabled && cfg.AccountID != "" {
			for i := range peers {
				if h.relayCloud.isCloudHost(ctx, cfg.AccountID, peers[i].Membership.Hub.ID) {
					peers[i].CloudAccountID = cfg.AccountID
				}
			}
		}
	}
	return peers, nil
}

func (h *Host) directPeerLookup(ctx context.Context) ([]byte, []p.ClientState, error) {
	key, err := h.App.Store.RemotePrivateKey()
	if err != nil {
		return nil, nil, err
	}
	peers, err := h.directPeers(ctx)
	return key, peers, err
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
		ok := h.refreshNodes(h.ctx)
		if ok {
			select {
			case <-h.ctx.Done():
				return
			case <-h.nodesChanged:
			}
			continue
		}
		timer := time.NewTimer(6 * time.Second)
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
func (h *Host) refreshNodes(ctx context.Context) bool {
	targets := map[string]multinode.Target{}
	key, err := h.App.Store.RemotePrivateKey()
	if err != nil {
		return false
	}
	sshChanged := map[string]bool{}
	sshHosts := map[string]string{}
	if h.sshPool != nil {
		if sshConfigs, serr := h.sshPeerConfigs(ctx); serr == nil {
			for _, cfg := range sshConfigs {
				if cfg.SSHHost != "" {
					sshHosts[cfg.NodeID] = cfg.SSHHost
				}
			}
			for _, id := range h.sshPool.SyncConfigs(sshConfigs) {
				sshChanged[id] = true
			}
		}
	}
	direct, err := h.directPeers(ctx)
	if err != nil {
		return false
	}
	customNames := map[string]string{}
	for _, st := range direct {
		st.Key = key
		id := st.Membership.Hub.ID
		if (p.IsSSHAddr(st.LANAddr) || sshHosts[id] != "") && strings.TrimSpace(st.HostName) != "" {
			customNames[id] = strings.TrimSpace(st.HostName)
		}
		targets[id] = multinode.Target{Info: p.Device{Identity: st.Membership.Hub, Name: st.HostName, Platform: st.HostPlatform}, LAN: &st}
	}
	h.nodesMu.Lock()
	defer h.nodesMu.Unlock()
	for _, st := range direct {
		if parent := h.nodes[st.Membership.Hub.ID]; parent != nil {
			if current, ok := parent.router.DirectState(); ok && current.DirectGrant == st.DirectGrant {
				parent.router.AddSharedTargets(targets)
			}
		}
	}
	for id, n := range h.nodes {
		t, ok := targets[id]
		old, _ := n.router.DirectState()
		if !ok || ((old.Via != nil || t.LAN.Via != nil) && (old.DirectGrant != t.LAN.DirectGrant || old.Via == nil || t.LAN.Via == nil || old.Via.DirectGrant != t.LAN.Via.DirectGrant)) {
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
			shouldWake := sshChanged[id] || n.lastLANAddr != lanAddr
			n.lastLANAddr = lanAddr
			n.customName = customNames[id]
			n.sshHost = sshHosts[id]
			n.router.Update(t)
			if shouldWake {
				n.wakeWatch()
			}
			continue
		}
		child, cancel := context.WithCancel(ctx)
		n := &connectedNode{
			router: multinode.New(t, &h.lanClient),
			cancel: func() {
				cancel()
				h.desktop.forwards.StopNode(id)
			},
			customName:  customNames[id],
			sshHost:     sshHosts[id],
			lastLANAddr: lanAddr,
			watchWake:   make(chan struct{}, 1),
		}
		h.nodes[id] = n
		h.wg.Add(1)
		go h.followNode(child, n)
	}
	return true
}
// normalizeFollowedOverview fills omitted Runs/Requests/Projects from pre-fix
// v0.7.0 peers on followNode's /overview?requests=1&runs=1 response into explicit
// empty slices so stale live state clears in n.view and marshals as [] on /api/nodes.
func normalizeFollowedOverview(view *NodeOverview, level p.AccessLevel) {
	if view.Runs == nil {
		view.Runs = p.SlicePtr([]model.Run{})
	}
	if view.Requests == nil {
		view.Requests = p.SlicePtr([]model.Request{})
	}
	if level.Allows(p.AccessWorkspace) && view.Projects == nil {
		if !view.Incremental || view.Reset || (!view.NoChanges && view.AllAgentIDs != nil) {
			view.Projects = p.SlicePtr([]model.Project{})
		}
	}
}

func mergeNodeOverview(prev, delta NodeOverview) NodeOverview {
	if !delta.Incremental || delta.Reset || prev.Node.NodeID == "" || prev.Node.NodeID != delta.Node.NodeID {
		if delta.Agents == nil {
			delta.Agents = []model.Agent{}
		}
		if delta.Chats == nil {
			delta.Chats = []model.Chat{}
		}
		if delta.Conversations == nil {
			delta.Conversations = []model.Conversation{}
		}
		delta.TagResources()
		return delta
	}
	merged := prev
	merged.Node = delta.Node
	merged.DelegationSettings = delta.DelegationSettings
	merged.PermissionSettings = delta.PermissionSettings
	merged.ChangeActionSettings = delta.ChangeActionSettings
	if delta.Runs != nil {
		merged.Runs = delta.Runs
	}
	if delta.Requests != nil {
		merged.Requests = delta.Requests
	}
	if delta.ActiveRuns != nil {
		merged.ActiveRuns = delta.ActiveRuns
	}
	merged.Cursor = delta.Cursor
	merged.SyncCursor = delta.SyncCursor
	merged.LastMutationID = delta.LastMutationID
	merged.Incremental = false
	merged.NoChanges = false
	merged.Reset = false
	merged.AllAgentIDs = nil
	merged.AllChatIDs = nil
	merged.AllConversationIDs = nil
	if delta.NoChanges {
		if delta.Projects != nil {
			merged.Projects = delta.Projects
		}
		merged.TagResources()
		return merged
	}
	if delta.AllAgentIDs != nil || len(delta.Agents) > 0 {
		if delta.Agents == nil {
			merged.Agents = []model.Agent{}
		} else {
			merged.Agents = delta.Agents
		}
		if delta.AgentGroups != nil {
			merged.AgentGroups = delta.AgentGroups
		}
		if delta.Projects != nil {
			merged.Projects = delta.Projects
		}
	}
	if delta.AllChatIDs != nil || len(delta.Chats) > 0 {
		var keep map[string]struct{}
		if delta.AllChatIDs != nil {
			ids := *delta.AllChatIDs
			keep = make(map[string]struct{}, len(ids))
			for _, id := range ids {
				keep[id] = struct{}{}
			}
		}
		byID := make(map[string]model.Chat, len(prev.Chats)+len(delta.Chats))
		for _, ch := range prev.Chats {
			if keep != nil {
				if _, ok := keep[ch.ID]; !ok {
					continue
				}
			}
			byID[ch.ID] = ch
		}
		for _, ch := range delta.Chats {
			byID[ch.ID] = ch
		}
		chats := make([]model.Chat, 0, len(byID))
		for _, ch := range byID {
			chats = append(chats, ch)
		}
		slices.SortFunc(chats, func(a, b model.Chat) int {
			if c := strings.Compare(b.UpdatedAt, a.UpdatedAt); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		})
		merged.Chats = chats
	}
	if delta.AllConversationIDs != nil || len(delta.Conversations) > 0 {
		var keep map[string]struct{}
		if delta.AllConversationIDs != nil {
			ids := *delta.AllConversationIDs
			keep = make(map[string]struct{}, len(ids))
			for _, id := range ids {
				keep[id] = struct{}{}
			}
		}
		byID := make(map[string]model.Conversation, len(prev.Conversations)+len(delta.Conversations))
		for _, cv := range prev.Conversations {
			if keep != nil {
				if _, ok := keep[cv.ID]; !ok {
					continue
				}
			}
			byID[cv.ID] = cv
		}
		for _, cv := range delta.Conversations {
			byID[cv.ID] = cv
		}
		convs := make([]model.Conversation, 0, len(byID))
		for _, cv := range byID {
			convs = append(convs, cv)
		}
		slices.SortFunc(convs, func(a, b model.Conversation) int {
			if c := strings.Compare(b.MessageAt, a.MessageAt); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		})
		merged.Conversations = convs
	}
	merged.TagResources()
	return merged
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
	var prevOnline bool
	var prevStatusRoute string
	var overviewDirty atomic.Bool
	var needFullOverview atomic.Bool
	overviewDirty.Store(true)
	needFullOverview.Store(true)
	var lastOverviewAt time.Time
	var lastProbeAt time.Time
	var lastDirectRescueAt time.Time
	var lastOverviewETag string
	var lastOverviewReqPath string
	var watchCursorMu sync.Mutex
	var watchCursor int64
	var watchEpoch string
	var offlineBackoff time.Duration
	var overviewFailBackoff time.Duration
	const minOverviewRefreshGap = 500 * time.Millisecond
	const minRelayOverviewRefreshGap = 1500 * time.Millisecond
	publishNodeOverview := func(nodeID string, seq int64, epoch string, broadcastToNodeChannel bool) {
		if nodeID == "" {
			return
		}
		broker := h.getLocalRealtimeBroker()
		if broker == nil {
			return
		}
		ev := model.Event{
			Type:     "node-overview",
			NodeID:   nodeID,
			Sequence: seq,
			Epoch:    epoch,
		}
		if broadcastToNodeChannel {
			_, _ = broker.PublishNoHistory(realtime.NodeOverviewChannel(nodeID), ev)
		}
		_, _ = broker.PublishNoHistory(realtime.LocalOverviewChannel, ev)
	}
	n.probeDirty.Store(true)
	for ctx.Err() == nil {
		status := n.router.Status()
		watchAlive := watchDone != nil && !closed(watchDone)
		probeInterval := nodeOnlineProbeInterval
		if watchAlive && probeInterval >= 2*time.Second {
			// When the SSE event stream is live, back off periodic /host probes
			// to avoid redundant control chatter while still tracking RTT/LAN upgrades.
			if status.Route == "relay" {
				probeInterval = 20 * time.Second
			} else {
				probeInterval = 12 * time.Second
			}
		}
		needProbe := lastProbeAt.IsZero() ||
			n.probeDirty.Swap(false) ||
			!status.Online ||
			status.Route == "" ||
			status.Denied ||
			!watchAlive ||
			time.Since(lastProbeAt) >= probeInterval
		if needProbe {
			n.router.Probe(ctx)
			if n.router.ConsumeHintUpgrade() {
				// Fresh LAN endpoint hints were learned over Relay; immediately
				// trigger a single upgrade probe while the hints are hot.
				n.probeDirty.Store(true)
				n.pokeWatch()
			}
			if n.router.RefreshShares(ctx) {
				select {
				case h.nodesChanged <- struct{}{}:
				default:
				}
				h.App.RemoteNodeChanged()
			}
			lastProbeAt = time.Now()
			status = n.router.Status()
			if status.Route == "" && !status.Denied && !status.Revoked && ctx.Err() == nil {
				if st, ok := n.router.DirectState(); ok && st.Via == nil && p.IsSSHAddr(st.LANAddr) {
					rescueForced := n.directRescueDirty.Swap(false)
					if (rescueForced || lastDirectRescueAt.IsZero() || time.Since(lastDirectRescueAt) >= sshDirectRescueInterval) &&
						n.directRescueRunning.CompareAndSwap(false, true) {
						lastDirectRescueAt = time.Now()
						h.nodesMu.RLock()
						sshHost := n.sshHost
						h.nodesMu.RUnlock()
						if sshHost == "" {
							sshHost = p.SSHHostFromAddr(st.LANAddr)
						}
						nodeID := status.NodeID
						nodeName := status.Name
						h.wg.Add(1)
						go func() {
							defer h.wg.Done()
							defer n.directRescueRunning.Store(false)
							if h.isSSHPeerShared(ctx, nodeID) {
								return
							}
							if verifiedAddr, rerr := h.tryUpgradeSSHPeerDirectNoSSH(ctx, nodeID, sshHost); rerr == nil && verifiedAddr != "" {
								slog.Info("auto-upgraded failing ssh peer to direct tls", "node", nodeID, "name", nodeName, "addr", verifiedAddr)
							}
						}()
					}
				}
			}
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
		statusTransitioned := status.Online != prevOnline || status.Route != prevStatusRoute
		prevOnline = status.Online
		prevStatusRoute = status.Route
		if status.Denied {
			h.nodesMu.Lock()
			n.view = NodeOverview{}
			h.nodesMu.Unlock()
			previousRoute = ""
			previousLevel = ""
			lastOverviewETag = ""
			lastOverviewReqPath = ""
			overviewFailBackoff = 0
			overviewDirty.Store(true)
			needFullOverview.Store(true)
			watchCursorMu.Lock()
			watchCursor, watchEpoch = 0, ""
			watchCursorMu.Unlock()
		} else if status.Route == "" {
			previousRoute = ""
			lastOverviewETag = ""
			lastOverviewReqPath = ""
			overviewFailBackoff = 0
			overviewDirty.Store(true)
			needFullOverview.Store(true)
			watchCursorMu.Lock()
			watchCursor, watchEpoch = 0, ""
			watchCursorMu.Unlock()
		}
		routeOrLevelChanged := previousRoute != status.Route || previousLevel != status.AccessLevel
		wantOverview := !status.Denied && status.Route != "" && (routeOrLevelChanged || overviewDirty.Load())
		var overviewCooldown time.Duration
		refreshGap := minOverviewRefreshGap
		if status.Route == "relay" && watchAlive {
			refreshGap = minRelayOverviewRefreshGap
		}
		if wantOverview && !routeOrLevelChanged && !lastOverviewAt.IsZero() {
			if gap := refreshGap - time.Since(lastOverviewAt); gap > 0 {
				wantOverview = false
				overviewCooldown = gap
			}
		}
		overviewUpdated := false
		overviewNoChanges := false
		overviewNeedsPeerBroadcast := false
		var publishedSeq int64
		var publishedEpoch string
		if wantOverview {
			overviewTimeout := 8 * time.Second
			if status.Route == "relay" {
				overviewTimeout = 15 * time.Second
			}
			var prevViewSeq int64
			var prevViewEpoch string
			var hasPrevView bool
			h.nodesMu.RLock()
			if n.view.Node.NodeID == status.NodeID && n.view.SyncCursor != nil && n.view.SyncCursor.Epoch != "" && n.view.SyncCursor.Sequence > 0 {
				hasPrevView = true
				prevViewSeq = n.view.SyncCursor.Sequence
				prevViewEpoch = n.view.SyncCursor.Epoch
			}
			h.nodesMu.RUnlock()

			reqPath := "/overview?requests=1&runs=1"
			if hasPrevView && !routeOrLevelChanged && !needFullOverview.Load() {
				reqPath += "&after=" + strconv.FormatInt(prevViewSeq, 10) + "&epoch=" + url.QueryEscape(prevViewEpoch)
			}
			timeout, cancel := context.WithTimeout(ctx, overviewTimeout)
			reqHeaders := http.Header{}
			reqHeaders.Set(p.HeaderRevalidate, "1")
			if lastOverviewETag != "" && lastOverviewReqPath == reqPath && !routeOrLevelChanged {
				reqHeaders.Set("If-None-Match", lastOverviewETag)
			}
			resp, err := n.router.Open(timeout, "GET", reqPath, nil, reqHeaders)
			var view NodeOverview
			discard := false
			notModified := false
			var respETag string
			if err == nil {
				respETag = resp.Header.Get("ETag")
				switch resp.StatusCode {
				case http.StatusOK:
					err = json.NewDecoder(resp.Body).Decode(&view)
					if err == nil {
						normalizeFollowedOverview(&view, status.AccessLevel)
					}
				case http.StatusNotModified:
					notModified = true
				default:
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
				lastOverviewETag = ""
				lastOverviewReqPath = ""
				overviewDirty.Store(true)
				needFullOverview.Store(true)
				n.probeDirty.Store(true)
				overviewFailBackoff = 0
				overviewUpdated = true
				overviewNeedsPeerBroadcast = true
			} else if notModified {
				n.lastSyncedAt = time.Now().UTC()
				previousRoute, previousLevel = status.Route, status.AccessLevel
				overviewDirty.Store(false)
				needFullOverview.Store(false)
				overviewFailBackoff = 0
			} else if err == nil && view.Node.NodeID == status.NodeID && bytes.Equal(view.Node.PublicKey, status.PublicKey) {
				wasReset := !view.Incremental || view.Reset
				overviewNoChanges = view.Incremental && view.NoChanges
				merged := mergeNodeOverview(n.view, view)
				n.view = merged
				n.lastSyncedAt = time.Now().UTC()
				lastOverviewETag = respETag
				lastOverviewReqPath = reqPath
				previousRoute, previousLevel = status.Route, status.AccessLevel
				overviewDirty.Store(false)
				needFullOverview.Store(false)
				overviewFailBackoff = 0
				viewCursor := merged.Cursor
				viewEpoch := ""
				if merged.SyncCursor != nil {
					viewEpoch = merged.SyncCursor.Epoch
					if merged.SyncCursor.Sequence > viewCursor {
						viewCursor = merged.SyncCursor.Sequence
					}
				}
				watchCursorMu.Lock()
				if viewEpoch != "" && viewEpoch != watchEpoch {
					watchEpoch = viewEpoch
					watchCursor = viewCursor
				} else if viewCursor > watchCursor {
					watchCursor = viewCursor
				}
				watchCursorMu.Unlock()
				overviewUpdated = true
				if wasReset || routeOrLevelChanged || !watchAlive {
					overviewNeedsPeerBroadcast = true
				}
				publishedSeq = viewCursor
				publishedEpoch = viewEpoch
			} else if err != nil {
				n.probeDirty.Store(true)
				if overviewFailBackoff <= 0 {
					overviewFailBackoff = 1500 * time.Millisecond
				} else {
					overviewFailBackoff = min(overviewFailBackoff*2, 8*time.Second)
				}
			}
			h.nodesMu.Unlock()
		}
		if statusTransitioned || (overviewUpdated && !overviewNoChanges) {
			if !overviewUpdated {
				watchCursorMu.Lock()
				publishedSeq, publishedEpoch = watchCursor, watchEpoch
				watchCursorMu.Unlock()
			}
			publishNodeOverview(status.NodeID, publishedSeq, publishedEpoch, statusTransitioned || overviewNeedsPeerBroadcast)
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
				watchStarted := time.Now()
				go func(done chan struct{}, after int64, ep string) {
					defer cancel()
					defer func() {
						close(done)
						if child.Err() != nil {
							return
						}
						if time.Since(watchStarted) >= time.Second {
							n.pokeWatch()
							return
						}
						go func() {
							timer := time.NewTimer(time.Second)
							defer timer.Stop()
							select {
							case <-ctx.Done():
							case <-timer.C:
								n.pokeWatch()
							}
						}()
					}()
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
								needFullOverview.Store(true)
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
									if rec.Type != "run-progress" && ev.Type != "run-progress" && ev.Type != "provider-usage" && ev.Type != "session-runtime" {
										patchedSteadyRun := false
										if ev.Type == "run" && ev.Run != nil && ev.Run.ID != "" && !ev.Run.Superseded && ev.Run.Status == "running" {
											h.nodesMu.Lock()
											if n.view.Runs != nil {
												runs := *n.view.Runs
												for idx := range runs {
													if runs[idx].ID == ev.Run.ID &&
														runs[idx].Status == ev.Run.Status &&
														runs[idx].SessionID == ev.Run.SessionID &&
														runs[idx].ChatID == ev.Run.ChatID &&
														runs[idx].Superseded == ev.Run.Superseded &&
														runs[idx].Quiet == ev.Run.Quiet &&
														runs[idx].CanPause == ev.Run.CanPause &&
														runs[idx].CanSteer == ev.Run.CanSteer {
														updated := slices.Clone(runs)
														updated[idx] = *ev.Run
														n.view.Runs = &updated
														if ev.Conversation != nil && ev.Conversation.ID != "" {
															for cIdx := range n.view.Conversations {
																if n.view.Conversations[cIdx].ID == ev.Conversation.ID {
																	cCopy := *ev.Conversation
																	cCopy.NodeID = nodeID
																	n.view.Conversations = slices.Clone(n.view.Conversations)
																	n.view.Conversations[cIdx] = cCopy
																	break
																}
															}
														}
														if ev.Sequence > n.view.Cursor {
															n.view.Cursor = ev.Sequence
														}
														if n.view.SyncCursor != nil && ev.Sequence > n.view.SyncCursor.Sequence && (ev.Epoch == "" || ev.Epoch == n.view.SyncCursor.Epoch) {
															sc := *n.view.SyncCursor
															sc.Sequence = ev.Sequence
															n.view.SyncCursor = &sc
														}
														patchedSteadyRun = true
														break
													}
												}
											}
											h.nodesMu.Unlock()
										}
										if !patchedSteadyRun {
											overviewDirty.Store(true)
											n.pokeWatch()
										}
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
		wait := probeInterval
		if status.Online && status.Route != "" && !status.Denied {
			offlineBackoff = 0
			if overviewCooldown > 0 && overviewCooldown < wait {
				wait = overviewCooldown
			}
			if overviewFailBackoff > 0 && overviewFailBackoff < wait {
				wait = overviewFailBackoff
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
		lastSynced := ""
		if !n.lastSyncedAt.IsZero() {
			lastSynced = n.lastSyncedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, NodeView{
			NodeOverview:     v,
			Route:            status.Route,
			RTT:              status.RTT,
			AccessMode:       status.AccessMode,
			CloudManaged:     status.CloudManaged,
			LastRoute:        status.LastRoute,
			DisconnectStage:  status.DisconnectStage,
			DisconnectReason: status.DisconnectReason,
			LastSeenAt:       status.LastSeenAt,
			LastSyncedAt:     lastSynced,
			SSHHost:          n.sshHost,
			CanWakeSSH:       n.sshHost != "",
		})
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
				allowMailbox := r.Header.Get(p.HeaderAllowDropbox) == "1"
				dropboxID := strings.TrimSpace(r.Header.Get(p.HeaderDropboxID))
				replaceSlot := strings.TrimSpace(r.Header.Get(p.HeaderDropboxReplaceKey))
				if h.relayCloud.tryEnqueueOfflineDropbox(out.Context(), nodeID, targetPub, out.Method, path, body, allowMailbox, dropboxID, replaceSlot) {
					hdr := make(http.Header)
					hdr.Set("Content-Type", "application/json")
					hdr.Set(p.HeaderDropboxQueued, "1")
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
