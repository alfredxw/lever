package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cgo "github.com/centrifugal/centrifuge-go"
	"lever/internal/realtime"
	p "lever/internal/remoteproto"
)

func subscribeNodeOverviewPair(client *cgo.Client, c *core, nodeID string) []*cgo.Subscription {
	var created []*cgo.Subscription
	for _, ch := range []string{realtime.NodeOverviewChannel(nodeID), realtime.NodeWorksChannel(nodeID)} {
		sub, err := client.NewSubscription(ch)
		if err != nil {
			continue
		}
		sub.OnPublication(func(e cgo.PublicationEvent) {
			if len(e.Data) > 0 {
				c.emit("node_event", string(e.Data))
			}
		})
		sub.OnSubscribed(func(e cgo.SubscribedEvent) {
			if e.WasRecovering && !e.Recovered {
				c.emit("refresh", "")
			}
		})
		_ = sub.Subscribe()
		created = append(created, sub)
	}
	return created
}

func subscribeChatPair(client *cgo.Client, c *core, nodeID, chatID string) []*cgo.Subscription {
	var created []*cgo.Subscription
	if chatSub, err := client.NewSubscription(realtime.NodeChatChannel(nodeID, chatID)); err == nil {
		chatSub.OnPublication(func(e cgo.PublicationEvent) {
			if len(e.Data) == 0 {
				return
			}
			if bytes.Contains(e.Data, []byte(`"reset"`)) {
				var check struct {
					Type string `json:"type"`
				}
				if json.Unmarshal(e.Data, &check) == nil && check.Type == "reset" {
					c.emit("chat_event", `{"nodeId":`+strconv.Quote(nodeID)+`,"chatId":`+strconv.Quote(chatID)+`,"event":{"type":"reset"}}`)
					return
				}
			}
			c.emit("chat_event", `{"nodeId":`+strconv.Quote(nodeID)+`,"chatId":`+strconv.Quote(chatID)+`,"event":`+string(e.Data)+`}`)
		})
		chatSub.OnSubscribed(func(e cgo.SubscribedEvent) {
			if e.WasRecovering && !e.Recovered {
				c.emit("chat_event", `{"nodeId":`+strconv.Quote(nodeID)+`,"chatId":`+strconv.Quote(chatID)+`,"event":{"type":"reset"}}`)
			}
		})
		_ = chatSub.Subscribe()
		created = append(created, chatSub)
	}

	if liveSub, err := client.NewSubscription(realtime.NodeLiveChannel(nodeID, chatID)); err == nil {
		liveSub.OnPublication(func(e cgo.PublicationEvent) {
			if len(e.Data) > 0 {
				c.emit("run_progress", `{"nodeId":`+strconv.Quote(nodeID)+`,"chatId":`+strconv.Quote(chatID)+`,"event":`+string(e.Data)+`}`)
			}
		})
		_ = liveSub.Subscribe()
		created = append(created, liveSub)
	}
	return created
}

// mobileRealtime maintains a SINGLE multiplexed Centrifuge WebSocket connection
// to Lever Hub (with SPKI TLS pinning and fresh Ed25519 per-reconnect tokens).
// It replaces separate SSE connections for space events, node overviews, works,
// and active chat + live streaming progress.
type mobileRealtime struct {
	core   *core
	st     p.ClientState
	client *cgo.Client

	mu       sync.Mutex
	closed   bool
	nodeSubs map[string][]*cgo.Subscription
	chatKey  string
	chatSubs []*cgo.Subscription
}

func newMobileRealtime(c *core, st p.ClientState) *mobileRealtime {
	wsOrigin := strings.TrimRight(st.Origin, "/")
	if strings.HasPrefix(wsOrigin, "https://") {
		wsOrigin = "wss://" + strings.TrimPrefix(wsOrigin, "https://")
	} else if strings.HasPrefix(wsOrigin, "http://") {
		wsOrigin = "ws://" + strings.TrimPrefix(wsOrigin, "http://")
	}
	wsURL := wsOrigin + st.SpacePath() + "/realtime"

	mr := &mobileRealtime{
		core:     c,
		st:       st,
		nodeSubs: make(map[string][]*cgo.Subscription),
	}

	client := cgo.NewJsonClient(wsURL, cgo.Config{
		TLSConfig:         st.TLSConfig(),
		NetDialContext:    p.HubDialContext,
		HandshakeTimeout:  8 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      5 * time.Second,
		MinReconnectDelay: 500 * time.Millisecond,
		MaxReconnectDelay: 15 * time.Second,
		GetToken: func(_ cgo.ConnectionTokenEvent) (string, error) {
			return realtime.SignDeviceToken(st.Membership.Token, st.Membership.SpaceID, st.Key)
		},
	})
	var everConnected atomic.Bool
	var needsResync atomic.Bool
	client.OnConnecting(func(e cgo.ConnectingEvent) {
		if e.Code == realtime.DisconnectInvalidated.Code || everConnected.Load() {
			needsResync.Store(true)
		}
	})
	client.OnError(func(_ cgo.ErrorEvent) {
		needsResync.Store(true)
	})
	client.OnConnected(func(_ cgo.ConnectedEvent) {
		everConnected.Store(true)
		if needsResync.Swap(false) || c.lastHubDevicesFailed.Load() {
			c.emit("refresh", "")
			mr.mu.Lock()
			activeKey := mr.chatKey
			mr.mu.Unlock()
			if nodeID, chatID, ok := strings.Cut(activeKey, "\x00"); ok && nodeID != "" && chatID != "" {
				c.emit("chat_event", `{"nodeId":`+strconv.Quote(nodeID)+`,"chatId":`+strconv.Quote(chatID)+`,"event":{"type":"reset"}}`)
			}
		}
	})
	mr.client = client

	// Subscribe to space:<spaceId> for devices/online/read/cleared/tasks updates.
	if spaceSub, err := client.NewSubscription(realtime.SpaceChannel(st.Membership.SpaceID)); err == nil {
		spaceSub.OnPublication(func(_ cgo.PublicationEvent) {
			c.emit("refresh", "")
		})
		spaceSub.OnSubscribed(func(e cgo.SubscribedEvent) {
			if e.WasRecovering && !e.Recovered {
				c.emit("refresh", "")
			}
		})
		_ = spaceSub.Subscribe()
	}

	return mr
}

func (mr *mobileRealtime) Start(ctx context.Context, initialNodeIDs []string) {
	mr.SyncNodes(initialNodeIDs)
	_ = mr.client.Connect()
	go func() {
		<-ctx.Done()
		mr.Close()
	}()
}

func (mr *mobileRealtime) Close() {
	mr.mu.Lock()
	if mr.closed {
		mr.mu.Unlock()
		return
	}
	mr.closed = true
	mr.mu.Unlock()
	mr.client.Close()
}

// SyncNodes ensures overview and works channels are subscribed for every
// paired executor/workstation in the space.
func (mr *mobileRealtime) SyncNodes(nodeIDs []string) {
	mr.mu.Lock()
	defer mr.mu.Unlock()
	if mr.closed {
		return
	}
	want := make(map[string]bool, len(nodeIDs))
	for _, id := range nodeIDs {
		if id != "" {
			want[id] = true
		}
	}
	for id, subs := range mr.nodeSubs {
		if !want[id] {
			for _, s := range subs {
				_ = s.Unsubscribe()
				_ = mr.client.RemoveSubscription(s)
			}
			delete(mr.nodeSubs, id)
		}
	}
	for id := range want {
		if _, exists := mr.nodeSubs[id]; exists {
			continue
		}
		mr.nodeSubs[id] = subscribeNodeOverviewPair(mr.client, mr.core, id)
	}
}

// WatchChat switches the active chat + ephemeral live streaming subscriptions
// on the single multiplexed Centrifuge connection.
func (mr *mobileRealtime) WatchChat(nodeID, chatID string) bool {
	mr.mu.Lock()
	defer mr.mu.Unlock()
	if mr.closed {
		return false
	}
	key := ""
	if nodeID != "" && chatID != "" {
		key = nodeID + "\x00" + chatID
	}
	if key == mr.chatKey {
		return true
	}
	for _, s := range mr.chatSubs {
		_ = s.Unsubscribe()
		_ = mr.client.RemoveSubscription(s)
	}
	mr.chatSubs = nil
	mr.chatKey = key
	if key == "" {
		return true
	}
	mr.chatSubs = subscribeChatPair(mr.client, mr.core, nodeID, chatID)
	return true
}

// directPeerRealtime maintains a single Ed25519 TLS-pinned Centrifuge WebSocket
// directly to a LAN Host's `/peer/v1/realtime` endpoint (supporting both direct-
// paired hosts and Hub-paired hosts reachable over the same LAN). It supervises
// address discovery, IP changes, Wi-Fi transitions, and grant renewal,
// multiplexing overview, works, active chat, and ephemeral live frames on one socket.
type directPeerRealtime struct {
	core      *core
	st        p.ClientState
	nodeID    string
	hubScoped bool
	connected atomic.Bool
	viaRelay  atomic.Bool

	mu             sync.Mutex
	closed         bool
	client         *cgo.Client
	overviewActive bool
	overviewSubs   []*cgo.Subscription
	chatID         string
	chatSubs       []*cgo.Subscription
	cancel         context.CancelFunc
	reconnect      chan struct{}
}

func newDirectPeerRealtime(c *core, st p.ClientState, nodeID string) *directPeerRealtime {
	if nodeID == "" {
		nodeID = st.Membership.Hub.ID
	}
	hubScoped := !st.IsDirect()
	return &directPeerRealtime{
		core:           c,
		st:             st,
		nodeID:         nodeID,
		hubScoped:      hubScoped,
		overviewActive: !hubScoped,
		reconnect:      make(chan struct{}, 1),
	}
}

func (dr *directPeerRealtime) IsConnected() bool {
	return dr != nil && dr.connected.Load()
}

func (dr *directPeerRealtime) IsViaRelay() bool {
	return dr != nil && dr.viaRelay.Load()
}

func (dr *directPeerRealtime) SetOverviewActive(active bool) {
	dr.mu.Lock()
	defer dr.mu.Unlock()
	if dr.closed || dr.overviewActive == active {
		return
	}
	dr.overviewActive = active
	if dr.client == nil {
		return
	}
	if active {
		if len(dr.overviewSubs) == 0 {
			dr.overviewSubs = subscribeNodeOverviewPair(dr.client, dr.core, dr.nodeID)
		}
		return
	}
	for _, s := range dr.overviewSubs {
		_ = s.Unsubscribe()
		_ = dr.client.RemoveSubscription(s)
	}
	dr.overviewSubs = nil
}

func (dr *directPeerRealtime) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	dr.mu.Lock()
	if dr.closed {
		dr.mu.Unlock()
		cancel()
		return
	}
	dr.cancel = cancel
	dr.mu.Unlock()
	go dr.supervise(ctx)
}

func (dr *directPeerRealtime) Reconnect() {
	select {
	case dr.reconnect <- struct{}{}:
	default:
	}
}

func (dr *directPeerRealtime) Close() {
	dr.mu.Lock()
	if dr.closed {
		dr.mu.Unlock()
		return
	}
	dr.connected.Store(false)
	dr.closed = true
	cancel := dr.cancel
	client := dr.client
	dr.client = nil
	dr.overviewSubs = nil
	dr.chatSubs = nil
	dr.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if client != nil {
		client.Close()
	}
}

func (dr *directPeerRealtime) WatchChat(chatID string) {
	dr.mu.Lock()
	defer dr.mu.Unlock()
	if dr.closed || dr.chatID == chatID {
		return
	}
	dr.chatID = chatID
	if dr.client == nil {
		return
	}
	for _, s := range dr.chatSubs {
		_ = s.Unsubscribe()
		_ = dr.client.RemoveSubscription(s)
	}
	dr.chatSubs = nil
	if chatID != "" {
		dr.chatSubs = subscribeChatPair(dr.client, dr.core, dr.nodeID, chatID)
	}
}

func (dr *directPeerRealtime) supervise(ctx context.Context) {
	var wasDisconnected atomic.Bool
	wasDisconnected.Store(!dr.hubScoped)
	for delay := time.Second; ctx.Err() == nil; delay = min(delay*2, 15*time.Second) {
		if dr.hubScoped && dr.core.directory.Route(dr.nodeID) != "lan" {
			return
		}
		probeCtx, probeCancel := context.WithTimeout(ctx, 3500*time.Millisecond)
		info, err := dr.core.lan.HostInfo(probeCtx, dr.st, dr.nodeID)
		probeCancel()
		if err != nil {
			if !dr.hubScoped {
				var he *p.HTTPError
				if errors.As(err, &he) && he.Revoked {
					dr.core.handleDirectRevoked(dr.st)
					return
				}
			}
			wasDisconnected.Store(true)
			if !dr.waitRetry(ctx, delay) {
				return
			}
			continue
		}
		if info.Node == nil || !info.Node.Supports(p.FeaturePeer) {
			wasDisconnected.Store(true)
			if !dr.waitRetry(ctx, delay) {
				return
			}
			continue
		}

		dialCtx, dialCancel := context.WithTimeout(ctx, 5*time.Second)
		target, err := dr.core.lan.DirectRealtimeTarget(dialCtx, dr.st, dr.nodeID)
		dialCancel()
		if err != nil {
			dr.viaRelay.Store(false)
			wasDisconnected.Store(true)
			if !dr.waitRetry(ctx, delay) {
				return
			}
			continue
		}
		dr.viaRelay.Store(strings.HasPrefix(target.URL, "wss://relay-peer.invalid/"))

		cycleCh := make(chan struct{}, 1)
		triggerCycle := func() {
			select {
			case cycleCh <- struct{}{}:
			default:
			}
		}

		var grantMu sync.Mutex
		currentGrant := target.Grant
		currentExp := target.GrantExpires

		var errCount atomic.Int32
		client := cgo.NewJsonClient(target.URL, cgo.Config{
			TLSConfig:         target.TLSConfig,
			NetDialContext:    target.DialContext,
			HandshakeTimeout:  8 * time.Second,
			ReadTimeout:       10 * time.Second,
			WriteTimeout:      5 * time.Second,
			MinReconnectDelay: 500 * time.Millisecond,
			MaxReconnectDelay: 10 * time.Second,
			GetToken: func(_ cgo.ConnectionTokenEvent) (string, error) {
				grantMu.Lock()
				g := currentGrant
				exp := currentExp
				grantMu.Unlock()
				if dr.hubScoped && (g == "" || (exp > 0 && exp <= time.Now().Unix()+30)) {
					rCtx, rCancel := context.WithTimeout(ctx, 5*time.Second)
					fresh, rErr := dr.core.lan.DirectRealtimeTarget(rCtx, dr.st, dr.nodeID)
					rCancel()
					if rErr == nil && fresh.Grant != "" {
						grantMu.Lock()
						currentGrant = fresh.Grant
						currentExp = fresh.GrantExpires
						g = fresh.Grant
						grantMu.Unlock()
					}
				}
				return realtime.SignLANToken(g, dr.st.Key)
			},
		})
		client.OnConnecting(func(e cgo.ConnectingEvent) {
			if e.Code == realtime.DisconnectInvalidated.Code {
				wasDisconnected.Store(true)
			}
			if dr.connected.Swap(false) {
				go dr.core.reconcileRealtimeRoutes()
			}
		})
		client.OnConnected(func(_ cgo.ConnectedEvent) {
			errCount.Store(0)
			if !dr.connected.Swap(true) {
				go dr.core.reconcileRealtimeRoutes()
			}
			if wasDisconnected.Swap(false) {
				dr.core.emit("refresh", "")
				dr.mu.Lock()
				activeChat := dr.chatID
				dr.mu.Unlock()
				if activeChat != "" {
					dr.core.emit("chat_event", `{"nodeId":`+strconv.Quote(dr.nodeID)+`,"chatId":`+strconv.Quote(activeChat)+`,"event":{"type":"reset"}}`)
				}
			}
		})
		client.OnError(func(_ cgo.ErrorEvent) {
			if errCount.Add(1) >= 3 {
				// Host IP/port may have rotated or authorization changed; re-resolve via HostInfo.
				triggerCycle()
			}
		})
		client.OnDisconnected(func(_ cgo.DisconnectedEvent) {
			// centrifuge-go emits OnDisconnected only on terminal disconnect
			// (e.g. DisconnectInvalidToken=3500 or server DisconnectUser=3503); re-probe
			// HostInfo immediately to detect revocation or recover.
			if dr.connected.Swap(false) {
				go dr.core.reconcileRealtimeRoutes()
			}
			if ctx.Err() == nil {
				triggerCycle()
			}
		})

		dr.mu.Lock()
		if dr.closed {
			dr.mu.Unlock()
			client.Close()
			return
		}
		dr.client = client
		if dr.overviewActive {
			dr.overviewSubs = subscribeNodeOverviewPair(client, dr.core, dr.nodeID)
		}
		if dr.chatID != "" {
			dr.chatSubs = subscribeChatPair(client, dr.core, dr.nodeID, dr.chatID)
		}
		dr.mu.Unlock()

		_ = client.Connect()
		delay = time.Second

		select {
		case <-ctx.Done():
			dr.detachClient(client)
			return
		case <-cycleCh:
			wasDisconnected.Store(true)
			dr.detachClient(client)
		case <-dr.reconnect:
			wasDisconnected.Store(true)
			dr.detachClient(client)
			delay = time.Second
		}
	}
}

func (dr *directPeerRealtime) detachClient(client *cgo.Client) {
	changed := dr.connected.Swap(false)
	dr.mu.Lock()
	if dr.client == client {
		dr.client = nil
		dr.overviewSubs = nil
		dr.chatSubs = nil
	}
	dr.mu.Unlock()
	client.Close()
	if changed {
		go dr.core.reconcileRealtimeRoutes()
	}
}

func (dr *directPeerRealtime) waitRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-dr.reconnect:
		return true
	case <-timer.C:
		return true
	}
}
