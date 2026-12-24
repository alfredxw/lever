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

const (
	lanRealtimeMaxErrors     = 2
	relayRealtimeMaxErrors   = 4
	resumeChatReconcileLimit = 15 * time.Second
)

func subscribeNodeOverviewPair(client *cgo.Client, c *core, nodeID string, onOverviewSub func(cgo.SubscribedEvent)) []*cgo.Subscription {
	var created []*cgo.Subscription
	overviewCh := realtime.NodeOverviewChannel(nodeID)
	for _, ch := range []string{overviewCh, realtime.NodeWorksChannel(nodeID)} {
		isOverview := ch == overviewCh
		sub, err := client.NewSubscription(ch, cgo.SubscriptionConfig{
			Positioned:  true,
			Recoverable: true,
		})
		if err != nil {
			continue
		}
		sub.OnPublication(func(e cgo.PublicationEvent) {
			if len(e.Data) > 0 {
				c.emit("node_event", string(e.Data))
			}
		})
		sub.OnSubscribed(func(e cgo.SubscribedEvent) {
			if isOverview && onOverviewSub != nil {
				onOverviewSub(e)
				return
			}
			if e.WasRecovering && !e.Recovered {
				c.emit("refresh", "")
			}
		})
		_ = sub.Subscribe()
		created = append(created, sub)
	}
	return created
}

func subscribeChatPair(client *cgo.Client, c *core, nodeID, chatID string, onChatSub func(cgo.SubscribedEvent)) []*cgo.Subscription {
	var created []*cgo.Subscription
	if chatSub, err := client.NewSubscription(realtime.NodeChatChannel(nodeID, chatID), cgo.SubscriptionConfig{
		Positioned:  true,
		Recoverable: true,
	}); err == nil {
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
			if onChatSub != nil {
				onChatSub(e)
				return
			}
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

// directPeerRealtime maintains a single Ed25519 TLS-pinned Centrifuge WebSocket
// directly to a Host's `/peer/v1/realtime` endpoint (over LAN or Blind Relay).
// It supervises address discovery, IP changes, Wi-Fi transitions, and
// multiplexing of overview, works, active chat, and ephemeral live frames on
// one socket.
type directPeerRealtime struct {
	core                       *core
	st                         p.ClientState
	nodeID                     string
	connected                  atomic.Bool
	viaRelay                   atomic.Bool
	reconcileFullRefreshOnSub  atomic.Bool
	reconcileOverviewOnSub     atomic.Bool
	reconcileChatOnSub         atomic.Bool
	reconcileChatUntilUnixNano atomic.Int64
	startedAtUnixNano          atomic.Int64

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
	return &directPeerRealtime{
		core:           c,
		st:             st,
		nodeID:         nodeID,
		overviewActive: true,
		reconnect:      make(chan struct{}, 1),
	}
}

// enableResumeReconcile closes the brief foreground-resume blind window where
// Swift/Kotlin's warm HTTP/2 refreshAll can finish before a newly recreated
// Centrifuge WebSocket finishes subscribing after watch(false) discarded its
// prior recovery offset.
func (dr *directPeerRealtime) enableResumeReconcile() {
	if dr == nil {
		return
	}
	dr.reconcileOverviewOnSub.Store(true)
	dr.reconcileChatOnSub.Store(true)
	dr.reconcileChatUntilUnixNano.Store(time.Now().Add(resumeChatReconcileLimit).UnixNano())
}

func (dr *directPeerRealtime) onOverviewSubscribed(e cgo.SubscribedEvent) {
	if e.WasRecovering && !e.Recovered {
		dr.reconcileFullRefreshOnSub.Store(false)
		dr.reconcileOverviewOnSub.Store(false)
		dr.core.emit("refresh", "")
		return
	}
	if dr.reconcileFullRefreshOnSub.Swap(false) {
		dr.reconcileOverviewOnSub.Store(false)
		dr.core.emit("refresh", "")
		return
	}
	if !e.WasRecovering && dr.reconcileOverviewOnSub.Swap(false) {
		dr.core.emit("node_event", `{"type":"sync","nodeId":`+strconv.Quote(dr.nodeID)+`}`)
	}
}

func (dr *directPeerRealtime) onChatSubscribed(chatID string, e cgo.SubscribedEvent) {
	dr.mu.Lock()
	current := dr.chatID
	dr.mu.Unlock()
	if current != chatID {
		return
	}
	if e.WasRecovering && !e.Recovered {
		dr.reconcileChatOnSub.Store(false)
		dr.core.emit("chat_event", `{"nodeId":`+strconv.Quote(dr.nodeID)+`,"chatId":`+strconv.Quote(chatID)+`,"event":{"type":"reset"}}`)
		return
	}
	if !dr.reconcileChatOnSub.Swap(false) {
		return
	}
	until := dr.reconcileChatUntilUnixNano.Load()
	if until == 0 || time.Now().UnixNano() < until {
		dr.core.emit("chat_event", `{"nodeId":`+strconv.Quote(dr.nodeID)+`,"chatId":`+strconv.Quote(chatID)+`,"event":{"type":"reset"}}`)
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
			dr.overviewSubs = subscribeNodeOverviewPair(dr.client, dr.core, dr.nodeID, dr.onOverviewSubscribed)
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
	dr.startedAtUnixNano.Store(time.Now().UnixNano())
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
		if dr.connected.Load() && !dr.overviewActive {
			// When the node overview channel is inactive, reconcile once on chat
			// subscription. When overviewSub is already live and connected, normal
			// chat switches already receive committed overview signals and initiate
			// their own single chat load without needing a synthetic second reset.
			dr.reconcileChatUntilUnixNano.Store(0)
			dr.reconcileChatOnSub.Store(true)
		}
		dr.chatSubs = subscribeChatPair(dr.client, dr.core, dr.nodeID, chatID, func(e cgo.SubscribedEvent) {
			dr.onChatSubscribed(chatID, e)
		})
	}
}

func (dr *directPeerRealtime) supervise(ctx context.Context) {
	// Only trigger a full refresh when recovering from a real disconnect/cycle
	// where the Centrifuge client lost its recovery offset; initial startup
	// already runs refreshAll concurrently in Swift/Kotlin, and brief in-client
	// reconnects recover missed publications via Centrifuge Positioned/Recoverable.
	var needsFullRefresh atomic.Bool
	for delay := time.Second; ctx.Err() == nil; delay = min(delay*2, 15*time.Second) {
		info, err := dr.core.lan.ProbeHost(ctx, dr.st, dr.nodeID)
		if err != nil {
			var he *p.HTTPError
			if errors.As(err, &he) && he.Revoked {
				if dr.st.Via == nil {
					dr.core.handleDirectRevoked(dr.st)
				}
				return
			}
			needsFullRefresh.Store(true)
			if !dr.waitRetry(ctx, delay) {
				return
			}
			continue
		}
		if info.Node == nil || !info.Node.Supports(p.FeaturePeer) {
			needsFullRefresh.Store(true)
			if !dr.waitRetry(ctx, delay) {
				return
			}
			continue
		}
		if dr.st.Via == nil && !p.IsSSHAddr(dr.st.LANAddr) && len(info.Node.LANAddrs) > 0 {
			if dr.core.lan.RememberHostAddrs(dr.st, dr.nodeID, info.Node.LANAddrs) &&
				p.IsRelayAddr(dr.core.lan.ActiveRouteAddress(dr.st, dr.nodeID)) {
				if upgraded, uerr := dr.core.lan.ProbeHost(ctx, dr.st, dr.nodeID); uerr == nil && upgraded.Node != nil {
					info = upgraded
				}
			}
		}

		dialCtx, dialCancel := context.WithTimeout(ctx, 5*time.Second)
		target, err := dr.core.lan.DirectRealtimeTarget(dialCtx, dr.st, dr.nodeID)
		dialCancel()
		if err != nil {
			dr.viaRelay.Store(false)
			needsFullRefresh.Store(true)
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

		currentGrant := target.Grant

		var errCount atomic.Int32
		client := cgo.NewJsonClient(target.URL, cgo.Config{
			TLSConfig:          target.TLSConfig,
			NetDialContext:     target.DialContext,
			Proxy:              target.Proxy,
			HandshakeTimeout:   10 * time.Second,
			ReadTimeout:        12 * time.Second,
			WriteTimeout:       12 * time.Second,
			MaxServerPingDelay: 5 * time.Second,
			EnableCompression:  true,
			MinReconnectDelay:  500 * time.Millisecond,
			MaxReconnectDelay:  6 * time.Second,
			GetToken: func(_ cgo.ConnectionTokenEvent) (string, error) {
				return realtime.SignLANToken(currentGrant, dr.st.Key)
			},
		})
		client.OnConnecting(func(e cgo.ConnectingEvent) {
			if e.Code == realtime.DisconnectInvalidated.Code {
				needsFullRefresh.Store(true)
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
			if needsFullRefresh.Swap(false) {
				dr.mu.Lock()
				overviewActive := dr.overviewActive
				hasActiveChat := dr.chatID != ""
				dr.mu.Unlock()
				if overviewActive {
					dr.reconcileOverviewOnSub.Store(false)
					dr.reconcileFullRefreshOnSub.Store(true)
				} else {
					dr.core.emit("refresh", "")
				}
				if hasActiveChat {
					dr.reconcileChatUntilUnixNano.Store(0)
					dr.reconcileChatOnSub.Store(true)
				} else {
					dr.reconcileChatOnSub.Store(false)
				}
			}
		})
		client.OnError(func(_ cgo.ErrorEvent) {
			// Fail over pinned LAN targets quickly so Host IP changes or Wi-Fi
			// departure switch to Relay in ~2-4s, while giving Relay sockets
			// enough in-place retries to preserve Centrifuge stream recovery
			// across brief cellular blips.
			maxErrors := int32(lanRealtimeMaxErrors)
			if dr.viaRelay.Load() {
				maxErrors = relayRealtimeMaxErrors
			}
			if errCount.Add(1) >= maxErrors {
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
			dr.overviewSubs = subscribeNodeOverviewPair(client, dr.core, dr.nodeID, dr.onOverviewSubscribed)
		}
		if dr.chatID != "" {
			chatID := dr.chatID
			dr.chatSubs = subscribeChatPair(client, dr.core, dr.nodeID, chatID, func(e cgo.SubscribedEvent) {
				dr.onChatSubscribed(chatID, e)
			})
		}
		dr.mu.Unlock()

		_ = client.Connect()
		delay = time.Second

		select {
		case <-ctx.Done():
			dr.detachClient(client)
			return
		case <-cycleCh:
			needsFullRefresh.Store(true)
			dr.detachClient(client)
		case <-dr.reconnect:
			needsFullRefresh.Store(true)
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
