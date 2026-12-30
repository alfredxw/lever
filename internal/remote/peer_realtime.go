package remote

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"lever/internal/model"
	"lever/internal/realtime"
	p "lever/internal/remoteproto"
)

func peerRealtimeUserID(hubID, spaceID, controllerID string) string {
	return hubID + "\x00" + spaceID + "\x00" + controllerID
}

func peerRealtimeLabels(userID string) map[string]string {
	parts := strings.Split(userID, "\x00")
	if len(parts) < 3 {
		return nil
	}
	return map[string]string{
		"hub":        parts[0],
		"space":      parts[1],
		"controller": parts[2],
	}
}

func (h *Host) scopeRealtimePolicy(ctx context.Context, scope model.SharedScope, controllerID string) (peerPolicy, bool) {
	var ownerUser string
	if err := h.App.Store.ReadDB().QueryRowContext(ctx,
		"SELECT coalesce(json_extract(credential,'$.userId'),'') FROM remote_memberships WHERE hub=? AND space=?",
		scope.HubID, scope.SpaceID).Scan(&ownerUser); err != nil || ownerUser == "" {
		return peerPolicy{}, false
	}
	pp, err := h.peerPolicy(ctx, peerActor{
		scope:  scope,
		user:   ownerUser,
		device: controllerID,
	})
	if err != nil || !pp.level.Allows(p.AccessChat) {
		return peerPolicy{}, false
	}
	return pp, true
}

func (h *Host) scopeAccessLevel(ctx context.Context, scope model.SharedScope) (p.AccessLevel, bool) {
	var level p.AccessLevel
	err := h.App.Store.ReadDB().QueryRowContext(ctx,
		`SELECT x.level FROM remote_memberships m JOIN remote_access x USING(hub,space)
		WHERE m.hub=? AND m.space=? AND json_extract(m.credential,'$.role') IN ('workstation','executor')`,
		scope.HubID, scope.SpaceID).Scan(&level)
	if err != nil || !level.Allows(p.AccessChat) {
		return "", false
	}
	return level, true
}

func (h *Host) authorizePeerChannel(ctx context.Context, scope model.SharedScope, controllerID, channel string) bool {
	pp, ok := h.scopeRealtimePolicy(ctx, scope, controllerID)
	if !ok {
		return false
	}
	prefix := "node:" + h.App.Store.DeviceID + ":"
	if !strings.HasPrefix(channel, prefix) {
		return false
	}
	rest := strings.TrimPrefix(channel, prefix)
	if rest == "overview" {
		return true
	}
	if rest == "works" {
		return pp.level.Allows(p.AccessWorkspace)
	}
	if chatID, ok := strings.CutPrefix(rest, "chat:"); ok {
		return h.peerChatVisible(ctx, scope.HubID, scope.SpaceID, chatID)
	}
	if chatID, ok := strings.CutPrefix(rest, "live:"); ok {
		return h.peerChatVisible(ctx, scope.HubID, scope.SpaceID, chatID)
	}
	if spec, ok := strings.CutPrefix(rest, "ws:"); ok {
		return pp.level.Allows(p.AccessWorkspace) && h.peerWorkspaceWatchAllowed(ctx, scope, spec)
	}
	return false
}

func (h *Host) ensurePeerRealtimeWatcherLocked() {
	if h.rtCancel != nil {
		return
	}
	parentCtx := h.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	rtCtx, rtCancel := context.WithCancel(parentCtx)
	h.rtCancel = rtCancel
	curCtx, curCancel := context.WithTimeout(parentCtx, 2*time.Second)
	initialCursor, err := h.App.Store.LatestEventSequence(curCtx)
	curCancel()
	go h.runPeerRealtimeWatcher(rtCtx, initialCursor, err == nil)
}

func (h *Host) ensurePeerRealtime(scope model.SharedScope) *realtime.Broker {
	if scope.HubID == "" || scope.SpaceID == "" {
		scope = model.SharedScope{HubID: h.App.Store.DeviceID, SpaceID: h.App.Store.DeviceID}
	}
	h.rtMu.Lock()
	defer h.rtMu.Unlock()
	if existing := h.rtByScope[scope]; existing != nil {
		if h.rtLastActive == nil {
			h.rtLastActive = make(map[model.SharedScope]time.Time)
		}
		h.rtLastActive[scope] = time.Now()
		return existing
	}
	var broker *realtime.Broker
	var err error
	broker, err = realtime.New(realtime.Config{
		CheckOrigin: func(*http.Request) bool { return true },
		Labels:      peerRealtimeLabels,
		AuthenticateToken: func(ctx context.Context, rawToken string) (string, error) {
			return h.authenticateLANRealtimeTokenForScope(ctx, scope, rawToken)
		},
		Authorize: func(ctx context.Context, userID, channel string) bool {
			parts := strings.Split(userID, "\x00")
			if len(parts) < 3 {
				return false
			}
			if parts[0] != scope.HubID || parts[1] != scope.SpaceID {
				return false
			}
			return h.authorizePeerChannel(ctx, scope, parts[2], channel)
		},
		OnSubscribe: func(_ context.Context, _, channel string) {
			h.onPeerWorkspaceSubscribe(scope, broker, channel)
		},
		OnUnsubscribe: func(_ context.Context, _, channel string) {
			h.onPeerWorkspaceUnsubscribe(scope, channel)
		},
	})
	if err != nil {
		return nil
	}
	if h.rtByScope == nil {
		h.rtByScope = make(map[model.SharedScope]*realtime.Broker)
	}
	if h.rtLastActive == nil {
		h.rtLastActive = make(map[model.SharedScope]time.Time)
	}
	h.rtByScope[scope] = broker
	h.rtLastActive[scope] = time.Now()
	h.ensurePeerRealtimeWatcherLocked()
	return broker
}

const peerRealtimeRecoveryGrace = 3 * time.Minute

type activePeerBroker struct {
	scope  model.SharedScope
	broker *realtime.Broker
}

func (h *Host) brokerRetainingHistoryLocked(scope model.SharedScope, broker *realtime.Broker, now time.Time) bool {
	if broker == nil {
		return false
	}
	if broker.NumClients() > 0 {
		if h.rtLastActive == nil {
			h.rtLastActive = make(map[model.SharedScope]time.Time)
		}
		h.rtLastActive[scope] = now
		return true
	}
	last := h.rtLastActive[scope]
	return !last.IsZero() && now.Sub(last) < peerRealtimeRecoveryGrace
}

// partitionPeerBrokers enforces the single delivery invariant for committed
// SQLite batches: every active or in-grace scope broker receives the batch into
// its Centrifuge history ring (publish), while zero-client brokers idle past
// peerRealtimeRecoveryGrace are evicted and closed so their goroutines and
// history buffers are reclaimed cleanly.
func (h *Host) partitionPeerBrokers(now time.Time) (publish []activePeerBroker, evicted []*realtime.Broker) {
	h.rtMu.Lock()
	defer h.rtMu.Unlock()
	for scope, broker := range h.rtByScope {
		if broker == nil {
			delete(h.rtByScope, scope)
			delete(h.rtLastActive, scope)
			continue
		}
		if h.brokerRetainingHistoryLocked(scope, broker, now) {
			publish = append(publish, activePeerBroker{scope: scope, broker: broker})
		} else {
			delete(h.rtByScope, scope)
			delete(h.rtLastActive, scope)
			evicted = append(evicted, broker)
			go h.releasePeerWorkspaceScope(scope)
		}
	}
	return publish, evicted
}

func (h *Host) evictIdlePeerBrokers(now time.Time) []*realtime.Broker {
	h.rtMu.Lock()
	var evicted []*realtime.Broker
	for scope, broker := range h.rtByScope {
		if broker == nil {
			delete(h.rtByScope, scope)
			delete(h.rtLastActive, scope)
			continue
		}
		if !h.brokerRetainingHistoryLocked(scope, broker, now) {
			delete(h.rtByScope, scope)
			delete(h.rtLastActive, scope)
			evicted = append(evicted, broker)
			go h.releasePeerWorkspaceScope(scope)
		}
	}
	h.rtMu.Unlock()
	return evicted
}

func closeEvictedPeerBrokers(brokers []*realtime.Broker) {
	for _, b := range brokers {
		if b == nil {
			continue
		}
		go func(broker *realtime.Broker) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = broker.Close(ctx)
			cancel()
		}(b)
	}
}

func (h *Host) connectedPeerBrokers() []activePeerBroker {
	now := time.Now()
	h.rtMu.Lock()
	defer h.rtMu.Unlock()
	var out []activePeerBroker
	for scope, broker := range h.rtByScope {
		if broker != nil && broker.NumClients() > 0 {
			if h.rtLastActive == nil {
				h.rtLastActive = make(map[model.SharedScope]time.Time)
			}
			h.rtLastActive[scope] = now
			out = append(out, activePeerBroker{scope: scope, broker: broker})
		}
	}
	return out
}

func (h *Host) hasConnectedPeerRealtimeClients() bool {
	h.rtMu.Lock()
	defer h.rtMu.Unlock()
	for _, broker := range h.rtByScope {
		if broker != nil && broker.NumClients() > 0 {
			return true
		}
	}
	return false
}

func (h *Host) hasPeerRealtimeClients() bool {
	now := time.Now()
	h.rtMu.Lock()
	defer h.rtMu.Unlock()
	for scope, broker := range h.rtByScope {
		if h.brokerRetainingHistoryLocked(scope, broker, now) {
			return true
		}
	}
	return false
}

func (h *Host) clearPeerRealtimeHistory(nodeID string) {
	if nodeID == "" {
		return
	}
	now := time.Now()
	prefix := "node:" + nodeID + ":"
	h.rtMu.Lock()
	brokers := make([]*realtime.Broker, 0, len(h.rtByScope))
	var evicted []*realtime.Broker
	for scope, broker := range h.rtByScope {
		if broker == nil {
			delete(h.rtByScope, scope)
			delete(h.rtLastActive, scope)
			continue
		}
		if !h.brokerRetainingHistoryLocked(scope, broker, now) {
			delete(h.rtByScope, scope)
			delete(h.rtLastActive, scope)
			evicted = append(evicted, broker)
			continue
		}
		brokers = append(brokers, broker)
	}
	h.rtMu.Unlock()
	for _, broker := range brokers {
		broker.MarkRecoveryGapPrefix(prefix)
	}
	closeEvictedPeerBrokers(evicted)
}

// runPeerRealtimeWatcher runs a single SQLite replay/hydration loop and fans out
// policy-filtered, sanitized events to scope brokers. Every committed batch is
// either published into a broker's recovery ring (active or within the 3-minute
// grace window) or marks a recovery gap so returning clients deterministically
// resync without silent event loss. Ephemeral live frames are dispatched through
// a single-owner latest-wins queue off the execution hot path.
func (h *Host) runPeerRealtimeWatcher(ctx context.Context, initialCursor int64, hasInitialCursor bool) {
	nodeID := h.App.Store.DeviceID
	prefix := "node:" + nodeID + ":"
	const liveVisCacheTTL = 500 * time.Millisecond
	const maxLiveVisCache = 512
	const maxLiveQueue = 512
	type liveVisKey struct {
		scope  model.SharedScope
		chatID string
	}
	type liveVisEntry struct {
		visible bool
		until   time.Time
		version uint64
	}
	type liveQueueKey struct {
		chatID string
		runID  string
		itemID string
	}

	liveCtx, liveCancel := context.WithCancel(ctx)
	var (
		liveMu      sync.Mutex
		livePending = make(map[liveQueueKey]model.Event, 8)
		liveWake    = make(chan struct{}, 1)
		liveDone    = make(chan struct{})
	)
	go func() {
		defer close(liveDone)
		liveVisCache := make(map[liveVisKey]liveVisEntry, 16)
		for {
			select {
			case <-liveCtx.Done():
				return
			case <-liveWake:
			}
			for {
				liveMu.Lock()
				if len(livePending) == 0 {
					liveMu.Unlock()
					break
				}
				batch := livePending
				livePending = make(map[liveQueueKey]model.Event, 8)
				liveMu.Unlock()

				targets := h.connectedPeerBrokers()
				if len(targets) == 0 {
					continue
				}
				now := time.Now()
				ver := h.policyVersion.Load()
				for _, e := range batch {
					if liveCtx.Err() != nil {
						return
					}
					for _, target := range targets {
						key := liveVisKey{scope: target.scope, chatID: e.ChatID}
						var visible bool
						if c, ok := liveVisCache[key]; ok && c.version == ver && now.Before(c.until) {
							visible = c.visible
						} else {
							probe := e
							ok, err := h.peerEventVisible(liveCtx, target.scope, false, "", &probe)
							if err != nil {
								continue
							}
							visible = ok
							if len(liveVisCache) >= maxLiveVisCache {
								clear(liveVisCache)
							}
							liveVisCache[key] = liveVisEntry{visible: ok, until: now.Add(liveVisCacheTTL), version: ver}
						}
						if !visible {
							continue
						}
						ev := e
						ev.NodeID = nodeID
						_, _ = target.broker.PublishNoHistory(realtime.NodeLiveChannel(nodeID, ev.ChatID), ev)
					}
				}
			}
		}
	}()
	defer func() {
		liveCancel()
		<-liveDone
	}()

	evictDone := make(chan struct{})
	go func() {
		defer close(evictDone)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				closeEvictedPeerBrokers(h.evictIdlePeerBrokers(now))
			}
		}
	}()
	defer func() { <-evictDone }()

	realtime.WatchStoreFrom(
		ctx,
		h.App.Store,
		initialCursor,
		hasInitialCursor,
		h.hasPeerRealtimeClients,
		func() {
			h.clearPeerRealtimeHistory(nodeID)
		},
		func(e model.Event) {
			if e.ChatID == "" || e.Progress == nil || !h.hasConnectedPeerRealtimeClients() {
				return
			}
			key := liveQueueKey{chatID: e.ChatID, runID: e.RunID, itemID: e.Progress.ID}
			liveMu.Lock()
			if _, exists := livePending[key]; !exists && len(livePending) >= maxLiveQueue {
				clear(livePending)
			}
			livePending[key] = e
			liveMu.Unlock()
			select {
			case liveWake <- struct{}{}:
			default:
			}
		},
		func(events []model.Event, reset bool, cursor int64) {
			publishTargets, evicted := h.partitionPeerBrokers(time.Now())
			closeEvictedPeerBrokers(evicted)
			for _, target := range publishTargets {
				if reset {
					resetEv := model.Event{Type: "reset", Sequence: cursor, Epoch: h.App.Store.Epoch(), NodeID: nodeID}
					realtime.RouteRemoteEvent(target.broker, nodeID, resetEv)
				}
				if len(events) == 0 {
					continue
				}
				level, ok := h.scopeAccessLevel(ctx, target.scope)
				if !ok {
					target.broker.MarkRecoveryGapPrefix(prefix)
					continue
				}
				allowWorkspace := level.Allows(p.AccessWorkspace)
				batchChatVis := make(map[string]bool, 4)
				for _, e := range events {
					ev := e
					var visible bool
					if ev.ChatID != "" {
						if cached, hit := batchChatVis[ev.ChatID]; hit {
							visible = cached
							if visible {
								ev.NodeID = nodeID
							}
						} else {
							v, err := h.peerEventVisible(ctx, target.scope, allowWorkspace, "", &ev)
							if err != nil {
								target.broker.MarkRecoveryGapPrefix(prefix)
								break
							}
							batchChatVis[ev.ChatID] = v
							visible = v
						}
					} else {
						v, err := h.peerEventVisible(ctx, target.scope, allowWorkspace, "", &ev)
						if err != nil {
							target.broker.MarkRecoveryGapPrefix(prefix)
							break
						}
						visible = v
					}
					if !visible {
						continue
					}
					projectPeerEvent(&ev, allowWorkspace)
					realtime.RouteRemoteEvent(target.broker, nodeID, ev)
				}
			}
		},
	)
}

func (h *Host) closePeerRealtime() {
	h.rtMu.Lock()
	cancel := h.rtCancel
	h.rtCancel = nil
	brokers := make([]*realtime.Broker, 0, len(h.rtByScope))
	for scope, broker := range h.rtByScope {
		brokers = append(brokers, broker)
		delete(h.rtByScope, scope)
	}
	h.rtMu.Unlock()
	if cancel != nil {
		cancel()
	}
	for _, broker := range brokers {
		if broker == nil {
			continue
		}
		ctx, c := context.WithTimeout(context.Background(), 2*time.Second)
		_ = broker.Close(ctx)
		c()
	}
	h.closeWebE2EESessions(model.SharedScope{}, "", webE2EEGoAwayShutdown, "host shutting down")
}

// authenticateLANRealtimeToken validates a per-connect Ed25519-signed LANToken
// carrying the controller's Host-issued SignedGrant and single-use nonce.
func (h *Host) authenticateLANRealtimeToken(ctx context.Context, rawToken string) (string, error) {
	return h.authenticateLANRealtimeTokenForScope(ctx, model.SharedScope{}, rawToken)
}

func (h *Host) authenticateLANRealtimeTokenForScope(ctx context.Context, expected model.SharedScope, rawToken string) (string, error) {
	tok, err := realtime.ParseLANToken(rawToken)
	if err != nil {
		return "", err
	}
	grant, err := p.ParseGrant(tok.Grant)
	if err != nil {
		return "", errors.New("invalid grant")
	}
	g := grant.Grant
	if (expected.HubID != "" && g.HubID != expected.HubID) || (expected.SpaceID != "" && g.SpaceID != expected.SpaceID) {
		return "", errors.New("scope mismatch")
	}
	now := time.Now()
	var policy int64
	var raw string
	if err := h.App.Store.ReadDB().QueryRowContext(ctx, "SELECT credential,policy FROM remote_memberships WHERE hub=? AND space=? AND lan=1", g.HubID, g.SpaceID).Scan(&raw, &policy); err != nil {
		return "", errors.New("LAN disabled")
	}
	var m p.Membership
	if json.Unmarshal([]byte(raw), &m) != nil || !m.Role.Executes() || policy <= 0 || policy != g.Policy || !grant.Authentic(m.Hub, h.App.Store.DeviceID, m.SpaceID) {
		return "", errors.New("invalid LAN authorization")
	}
	if !tok.Verify(g.Controller.PublicKey, now) {
		return "", errors.New("invalid LAN token signature")
	}
	if !h.consumeLANNonce(tok.Nonce, now.Unix()) {
		return "", errors.New("replayed LAN nonce")
	}
	_, via := ctx.Value(ingressKey{}).(sshIngressIdentity)
	if via || g.Via != "" {
		if _, ok := authorizedIngress(ctx, g); !ok || g.UserID != m.UserID {
			return "", errors.New("invalid SSH gateway")
		}
	} else if g.Expires <= now.Unix() {
		var trusted bool
		if err := h.App.Store.ReadDB().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=? AND pub=? AND (expires_at=0 OR expires_at>?))", g.HubID, g.SpaceID, g.Controller.ID, g.Controller.PublicKey, now.Unix()).Scan(&trusted); err != nil || !trusted || m.UserID != g.UserID {
			return "", errors.New("expired LAN grant")
		}
	} else if g.Expires > now.Add(5*time.Minute+5*time.Second).Unix() {
		return "", errors.New("invalid LAN expiry")
	}
	actor := peerActor{
		scope:    model.SharedScope{HubID: g.HubID, SpaceID: g.SpaceID},
		user:     g.UserID,
		device:   g.Controller.ID,
		draining: g.Draining,
		lan:      &g,
	}
	pp, err := h.peerPolicy(ctx, actor)
	if err != nil || !pp.level.Allows(p.AccessChat) {
		return "", errors.New("peer access denied")
	}
	return peerRealtimeUserID(g.HubID, g.SpaceID, g.Controller.ID), nil
}

func (h *Host) disconnectPeerRealtime(hubID, spaceID, controllerID string) {
	if h == nil || hubID == "" || spaceID == "" || controllerID == "" {
		return
	}
	h.policyVersion.Add(1)
	scope := model.SharedScope{HubID: hubID, SpaceID: spaceID}
	h.closeWebE2EESessions(scope, controllerID, webE2EEGoAwayRevoked, "controller revoked")
	h.rtMu.Lock()
	broker := h.rtByScope[scope]
	h.rtMu.Unlock()
	if broker == nil {
		return
	}
	_ = broker.DisconnectUserWith(peerRealtimeUserID(hubID, spaceID, controllerID), realtime.DisconnectRevoked)
}

func (h *Host) invalidatePeerRealtimeScope(scope model.SharedScope, terminal bool) {
	if h == nil || scope.HubID == "" || scope.SpaceID == "" {
		return
	}
	if terminal {
		h.closeWebE2EESessions(scope, "", webE2EEGoAwayRevoked, "access revoked")
	}
	h.rtMu.Lock()
	broker := h.rtByScope[scope]
	h.rtMu.Unlock()
	if broker == nil {
		return
	}
	broker.MarkRecoveryGapPrefix("node:" + h.App.Store.DeviceID + ":")
	code := realtime.DisconnectInvalidated
	if terminal {
		code = realtime.DisconnectRevoked
	}
	_ = broker.DisconnectAll(code)
}

func (h *Host) invalidateAllPeerRealtime(terminal bool) {
	if h == nil {
		return
	}
	if terminal {
		h.closeWebE2EESessions(model.SharedScope{}, "", webE2EEGoAwayRevoked, "access revoked")
	}
	h.rtMu.Lock()
	brokers := make([]*realtime.Broker, 0, len(h.rtByScope))
	for _, broker := range h.rtByScope {
		if broker != nil {
			brokers = append(brokers, broker)
		}
	}
	h.rtMu.Unlock()
	prefix := "node:" + h.App.Store.DeviceID + ":"
	code := realtime.DisconnectInvalidated
	if terminal {
		code = realtime.DisconnectRevoked
	}
	for _, broker := range brokers {
		broker.MarkRecoveryGapPrefix(prefix)
		_ = broker.DisconnectAll(code)
	}
}

func (h *Host) serveLANRealtime(w http.ResponseWriter, r *http.Request) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "websocket upgrade required", http.StatusUpgradeRequired)
		return
	}
	scope := model.SharedScope{
		HubID:   strings.TrimSpace(r.URL.Query().Get("hub")),
		SpaceID: strings.TrimSpace(r.URL.Query().Get("space")),
	}
	if scope.HubID == "" && scope.SpaceID == "" {
		scope = model.SharedScope{HubID: h.App.Store.DeviceID, SpaceID: h.App.Store.DeviceID}
	} else if scope.HubID == "" || scope.SpaceID == "" {
		http.Error(w, "invalid scope", http.StatusBadRequest)
		return
	}
	var allowed bool
	if err := h.App.Store.ReadDB().QueryRowContext(
		r.Context(),
		"SELECT EXISTS(SELECT 1 FROM remote_memberships WHERE hub=? AND space=? AND lan=1)",
		scope.HubID, scope.SpaceID,
	).Scan(&allowed); err != nil || !allowed {
		http.Error(w, "LAN realtime unavailable for scope", http.StatusForbidden)
		return
	}
	broker := h.ensurePeerRealtime(scope)
	if broker == nil {
		http.Error(w, "realtime unavailable", http.StatusServiceUnavailable)
		return
	}
	ctrl := http.NewResponseController(w)
	_ = ctrl.SetReadDeadline(time.Time{})
	_ = ctrl.SetWriteDeadline(time.Time{})
	broker.ServeClient(w, r, "")
}

func (h *Host) peerChatVisible(ctx context.Context, hubID, spaceID, chatID string) bool {
	if chatID == "" {
		return false
	}
	var exists bool
	err := h.App.Store.ReadDB().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM peer_chats WHERE hub=? AND space=? AND chat_id=?)", hubID, spaceID, chatID).Scan(&exists)
	return err == nil && exists
}

func (q *peerRequest) serveRealtime(w http.ResponseWriter, r *http.Request) (any, error) {
	broker := q.host.ensurePeerRealtime(q.actor.scope)
	if broker == nil {
		http.Error(w, "realtime unavailable", http.StatusServiceUnavailable)
		return nil, nil
	}
	ctrl := http.NewResponseController(w)
	_ = ctrl.SetReadDeadline(time.Time{})
	_ = ctrl.SetWriteDeadline(time.Time{})
	uid := peerRealtimeUserID(q.actor.scope.HubID, q.actor.scope.SpaceID, q.actor.device)
	broker.ServeClient(w, r, uid)
	return nil, nil
}
